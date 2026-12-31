package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
)

func TestWorkspaceWriteRequiresContentPermission(t *testing.T) {
	engine := New(func(context.Context) error { return nil })
	events := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev struct{ Action string }
		if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
			t.Error(err)
		}
		events <- ev.Action
		_, _ = w.Write([]byte(`{"code":200,"data":{}}`))
	}))
	defer srv.Close()
	client, err := provider.New(srv.URL, "ak_test", strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	RegisterConsole(engine, &handoffPlatform{origins: Origins{Console: "https://console.example.com", OA: "https://oa.example.com"}}, WorkspaceRoutes(nil, client))
	for path, method := range map[string]string{"/performance": "GET", "/topics/1a": "GET", "/drafts/1/topic?appid=wx1": "GET", "/topics": "POST", "/topics/1": "PATCH", "/plans/1/start": "POST", "/plans/date": "PUT"} {
		req := httptest.NewRequest(method, "https://oa.example.com/api/oa/v1/tenants/42/workspace"+path, nil)
		req.AddCookie(&http.Cookie{Name: oaCookie, Value: strings.Repeat("c", 64)})
		req.Header.Set("Origin", "https://oa.example.com")
		req.Header.Set("X-Workspace-Request", "1")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Errorf("%s: %d", path, w.Code)
		}
		if method != "GET" {
			select {
			case got := <-events:
				if got != "oa.workspace.denied" {
					t.Error(got)
				}
			default:
				t.Error("missing denial audit")
			}
		}
	}
}

type editorSession struct{ *handoffPlatform }

func (s editorSession) WorkspaceSession(ctx context.Context, tid, ref, creator string) (provider.Workspace, error) {
	op, err := s.testSessions.WorkspaceSession(ctx, tid, ref, creator)
	op.Permissions = []string{"oa.content.manage"}
	return op, err
}

func TestWorkspaceWriteAuditScope(t *testing.T) {
	db := testdb.Open(t)
	ids := testdb.IDGen(t, db, "official_topic", "official_content_plan", "official_platform_draft")
	content := officialcontent.New(officialcontent.Deps{Jobs: officialcontent.NewRepository(db, ids)})
	type record struct {
		Action, AppID, Binding string
		Code                   int
	}
	events := make(chan record, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event record
		if !strings.HasSuffix(r.URL.Path, "/audit") || json.NewDecoder(r.Body).Decode(&event) != nil {
			t.Error("expected audit")
		}
		events <- event
		_, _ = w.Write([]byte(`{"code":200,"data":{}}`))
	}))
	defer srv.Close()
	client, err := provider.New(srv.URL, "ak_test", strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	engine := New(func(context.Context) error { return nil })
	RegisterConsole(engine, editorSession{&handoffPlatform{origins: Origins{Console: "https://console.example.com", OA: "https://oa.example.com"}}}, WorkspaceRoutes(content, client))
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "https://oa.example.com/api/oa/v1/tenants/42/workspace"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: oaCookie, Value: strings.Repeat("c", 64)})
		req.Header.Set("Origin", "https://oa.example.com")
		req.Header.Set("X-Workspace-Request", "1")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	write := func(method, path, body string, want record) string {
		t.Helper()
		w := request(method, path, body)
		if w.Code != want.Code || strings.Contains(w.Body.String(), "current") {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("want %+v got %+v", want, got)
			}
		default:
			t.Fatal("missing audit")
		}
		return w.Body.String()
	}
	body := write("POST", "/topics", `{"title":"共享选题","plans":[{"appid":"wx1"}]}`, record{Action: "oa.topic.create", Code: 200})
	var topic officialcontent.Topic
	if json.Unmarshal([]byte(body), &topic) != nil || len(topic.Plans) != 1 {
		t.Fatal(body)
	}
	id := strconv.FormatInt(topic.Plans[0].ID, 10)
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_platform_draft WHERE id IN (SELECT draft_id FROM official_content_plan WHERE id=?)", id)
		testdb.Exec(t, db, "DELETE FROM official_content_plan WHERE id=?", id)
		testdb.Exec(t, db, "DELETE FROM official_topic WHERE id=?", topic.ID)
	})
	path := "/topics/" + strconv.FormatInt(topic.ID, 10)
	body = write("PATCH", path, `{"title":"共享选题","version":"1","plans":[{"appid":"wx1","id":"`+id+`","withdraw":true}]}`, record{Action: "oa.topic.update", Code: 200})
	if json.Unmarshal([]byte(body), &topic) != nil || len(topic.Plans) != 0 {
		t.Fatal("explicit withdrawal failed", body)
	}
	body = write("PATCH", path, `{"title":"共享选题","version":"2","plans":[{"appid":"wx1"}]}`, record{Action: "oa.topic.update", Code: 200})
	if json.Unmarshal([]byte(body), &topic) != nil || len(topic.Plans) != 1 {
		t.Fatal(body)
	}
	id = strconv.FormatInt(topic.Plans[0].ID, 10)
	write("POST", "/plans/0/start", "{}", record{Action: "oa.workspace.denied", Code: 404})
	write("POST", "/plans/"+id+"/start", "{}", record{"oa.plan.start", "wx1", "current", 200})
	write("PUT", "/plans/date", `{"appid":"wx1","id":"`+id+`","version":"2","date":"2040-01-01"}`, record{"oa.plan.date", "wx1", "current", 200})

	// The route closure is shared across callers. Concurrent failures cannot
	// change the action on successful retries.
	var wg sync.WaitGroup
	for _, planID := range []string{id, "0", id, "0"} {
		wg.Go(func() { request("POST", "/plans/"+planID+"/start", "{}") })
	}
	wg.Wait()
	counts := map[record]int{}
	close(events)
	for event := range events {
		counts[event]++
	}
	if counts[record{"oa.plan.start", "wx1", "current", 200}] != 2 || counts[record{Action: "oa.workspace.denied", Code: 404}] != 2 {
		t.Fatal(counts)
	}
}
