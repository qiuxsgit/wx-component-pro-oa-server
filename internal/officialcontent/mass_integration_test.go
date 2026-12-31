package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestMassEarlyCallbackAndResumption(t *testing.T) {
	for _, scenario := range []string{"immediate", "early success", "receipt conflict", "reject and retry"} {
		t.Run(scenario, func(t *testing.T) { checkScheduledMass(t, scenario) })
	}
}

func checkScheduledMass(t *testing.T, scenario string) {
	db := testdb.Open(t)
	scope := Scope{TenantID: 92227, AppID: "wxmass-test", Recheck: func(context.Context) error { return nil }}
	ctx := provider.WithAccess(t.Context(), provider.Access{Binding: "verified", ServiceAccount: true, Verified: true, UserID: 17, FuncIDs: []int{7, 11, 2}, Permissions: []string{"oa.mass.send", "oa.fans.view"}})
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_publish_job WHERE tenant_id=?", scope.TenantID)
		testdb.Exec(t, db, "DELETE FROM official_mass_batch WHERE appid=?", scope.AppID)
		testdb.Exec(t, db, "DELETE FROM official_fan WHERE tenant_id=?", scope.TenantID)
	})
	s := New(Deps{Profiles: publishTestAccount{}, Tokens: publishTestAccount{}, Jobs: NewRepository(db, testdb.IDGen(t, db, "official_publish_job", "official_mass_batch")), Cache: cache.NewLocal()})
	var calls, deletes atomic.Int32
	event := func(id int) error {
		raw := fmt.Sprintf(`<xml><MsgID>%d</MsgID><Status>send success</Status><TotalCount>2</TotalCount><FilterCount>2</FilterCount><SentCount>2</SentCount><ErrorCount>0</ErrorCount><ArticleUrlResult><ResultList><item><ArticleIdx>1</ArticleIdx><ArticleUrl>https://mp.weixin.qq.com/s/a</ArticleUrl></item></ResultList></ArticleUrlResult></xml>`, id)
		return s.Handle(ctx, &callback.Message{AuthorizerAppid: scope.AppID, Event: "MASSSENDJOBFINISH", Raw: []byte(raw)})
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/task-access":
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"operator_id":"17","binding":"verified","func_ids":[7,11,2],"verified":true,"service_account":true,"permissions":["oa.mass.send","oa.fans.view"]}}`)
		case "/cgi-bin/message/mass/delete":
			deletes.Add(1)
			// A concurrent receipt changed the task after the irreversible request.
			if _, err := db.ExecContext(ctx, "UPDATE official_publish_job SET version=version+1 WHERE tenant_id=? AND appid=?", scope.TenantID, scope.AppID); err != nil {
				t.Error(err)
			}
			_, _ = fmt.Fprint(w, `{"errcode":0}`)
		case "/cgi-bin/draft/get":
			_, _ = fmt.Fprint(w, `{"news_item":[{"title":"春天","content":"<p>春</p>"}]}`)
		case "/cgi-bin/message/mass/send":
			var payload struct {
				To []string          `json:"touser"`
				MP map[string]string `json:"mpnews"`
			}
			if e := json.NewDecoder(r.Body).Decode(&payload); e != nil {
				t.Error(e)
			}
			n := calls.Add(1)
			if n == 1 {
				if len(payload.To) != 10000 || payload.MP["media_id"] != "mid" {
					t.Error("unexpected batch 1", len(payload.To))
				}
				if scenario == "reject and retry" {
					_, _ = fmt.Fprint(w, `{"errcode":45011,"errmsg":"rate limit"}`)
					return
				}
				// An unsubscribe may arrive between submitting a full batch and receiving its ticket.
				if err := s.ForgetRecipient(ctx, scope, "sample10003"); err != nil {
					t.Error(err)
				}
				if err := s.ForgetRecipient(ctx, scope, "sample9"); err != nil {
					t.Error(err)
				}
				if err := event(201); err != nil {
					t.Error(err)
				}
			} else if len(payload.To) != 2 || payload.MP["media_id"] != "556" || payload.To[0] != "sample10001" {
				t.Error("unexpected batch 2", len(payload.To))
			}
			_, _ = fmt.Fprintf(w, `{"msg_id":%d,"msg_data_id":556}`, 200+n)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s.Wx = wxopen.NewClient(wxopen.WithBaseURL(upstream.URL))
	input := Audience{Kind: "openids"}
	for i := 1; i <= 10003; i++ {
		input.OpenIDs = append(input.OpenIDs, fmt.Sprint("sample", i))
	}
	data, _ := json.Marshal(input.OpenIDs)
	testdb.Exec(t, db, `INSERT INTO official_fan (id,tenant_id,appid,ownership_binding,openid,unionid,remark,wx_remark,scene,followed)
 SELECT 200000+n,?,?,'verified',oid,'','','','',0 FROM JSON_TABLE(?, '$[*]' COLUMNS(n FOR ORDINALITY,oid VARCHAR(128) PATH '$')) AS t`, scope.TenantID, scope.AppID, data)
	d, err := s.GetDraft(ctx, scope.AppID, "mid")
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC().Add(time.Hour).Truncate(5 * time.Minute)
	in := PublishInput{Mode: "mass", Audience: input, MediaID: "mid", Revision: d.Revision}
	if scenario != "immediate" {
		in.ScheduledAt = &when
	}
	j, err := s.StartPublication(ctx, scope, in)
	if err != nil {
		t.Fatal(err)
	}
	if in.ScheduledAt != nil {
		if scenario == "receipt conflict" {
			// Another job owns this message ID. Every attempt to persist the returned ticket must conflict.
			testdb.Exec(t, db, "INSERT INTO official_mass_batch (id,appid,msg_id,job_id,batch_index) VALUES(-1,?,'201',-1,1)", scope.AppID)
		}
		client, err := provider.New(upstream.URL, "ak_test", "unit-test")
		if err != nil {
			t.Fatal(err)
		}
		s.ExternalPublishing = true
		past := time.Now().UTC().Add(-time.Hour)
		j.ScheduledAt, j.private.NextAt = &past, &past
		j, err = s.persist(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		stats, err := s.RunPublishDue(ctx, client.TaskAccess)
		if err != nil || stats.Due != 1 || stats.Claimed != 1 || stats.Backlog != 0 || calls.Load() != 1 {
			t.Fatal(stats, calls.Load(), err)
		}
		j, err = s.Jobs.get(ctx, scope, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		switch scenario {
		case "receipt conflict":
			if stats.Failed != 1 || j.Status != "submitting" {
				t.Fatal(stats, j.Status)
			}
			return
		case "reject and retry":
			if stats.Failed != 1 || j.Status != "pending" || j.private.Retries != 1 {
				t.Fatal(stats, j.Status)
			}
			return
		}
		if stats.Failed != 0 {
			t.Fatal(stats)
		}
	}
	if j.Status != "pending" || calls.Load() != 1 || len(j.private.Audience.OpenIDs) != 2 {
		t.Fatalf("first: %v %s %d %d", err, j.Status, calls.Load(), len(j.private.Audience.OpenIDs))
	}
	if err = event(201); err != nil {
		t.Fatal(err)
	}
	j, err = s.GetPublishJob(ctx, scope, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, _, err = s.executePublication(ctx, scope, j)
	if err != nil || j.Status != "processing" || calls.Load() != 2 {
		t.Fatal(err, j.Status, calls.Load())
	}
	denied := provider.WithAccess(t.Context(), provider.Access{Binding: "verified", UserID: 94})
	if _, e := s.RefreshPublishJob(denied, scope, j.ID); !errors.Is(e, provider.ErrForbidden) {
		t.Error("member could change task", e)
	}
	if err = event(202); err != nil {
		t.Fatal(err)
	}
	j, err = s.GetPublishJob(ctx, scope, j.ID)
	if err != nil || j.Status != "succeeded" || j.activeSlot() || len(j.private.Audience.OpenIDs) > 0 || articleText(j.Articles[0], "article_url") == "" {
		t.Fatal(err, j.Status)
	}
	_, total, err := s.ListPublishJobs(ctx, scope, 0, 10, JobFilter{Mode: "mass", Query: "春", From: time.Now().Add(-48 * time.Hour).Format(time.DateOnly)})
	if err != nil || total != 1 {
		t.Fatal(total, err)
	}
	j, err = s.DeletePublication(ctx, scope, j.ID, 1)
	if err != nil || j.Status != "succeeded" || len(j.DeletedIndexes) != 1 {
		t.Fatal(j.Status, err)
	}
	_, err = s.DeletePublication(ctx, scope, j.ID, 1)
	if err != nil || deletes.Load() != 1 {
		t.Fatal("delete replay", err, deletes.Load())
	}
}
