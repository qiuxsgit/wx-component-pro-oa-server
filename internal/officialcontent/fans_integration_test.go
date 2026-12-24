package officialcontent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestFanLifecycle(t *testing.T) {
	db := testdb.Open(t)
	scope := Scope{AppID: "wx" + rand.Text(), TenantID: 8761}
	access := provider.Access{TenantID: scope.TenantID, AppID: scope.AppID, Binding: "test", Verified: true, FuncIDs: []int{100}}
	ctx := provider.WithAccess(t.Context(), access)
	roster := make([]string, 101)
	for i := range roster {
		roster[i] = fmt.Sprint("fan", i)
	}
	var mu sync.Mutex
	tagged := fanSet{}
	var sizes []int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/cgi-bin/user/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"openid": r.URL.Query().Get("openid"), "subscribe": 0})
		case "/cgi-bin/user/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"count": 101, "total": 101, "data": map[string]any{"openid": roster}})
		case "/cgi-bin/user/info/batchget":
			var list struct {
				Users []wxopen.FanProfile `json:"user_list"`
			}
			if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
				t.Error(err)
			}
			if len(list.Users) > 100 {
				t.Error("too many profiles")
			}
			yes := 1
			for i, p := range list.Users {
				list.Users[i].Subscribe = &yes
				list.Users[i].Tags = []wxopen.OfficialID{}
				if tagged[p.OpenID] {
					list.Users[i].Tags = []wxopen.OfficialID{"4"}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"user_info_list": list.Users})
		case "/cgi-bin/tags/get":
			_, _ = w.Write([]byte(`{"tags":[{"id":4,"name":"online"}]}`))
		case "/cgi-bin/tags/members/batchuntagging":
			_, _ = w.Write([]byte(`{"errcode":-1}`))
		case "/cgi-bin/tags/members/batchtagging":
			var in struct {
				IDs []string `json:"openid_list"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			sizes = append(sizes, len(in.IDs))
			for _, id := range in.IDs {
				if len(sizes) > 2 || !slices.Contains(roster[:3], id) {
					tagged[id] = true
				}
			}
			_, _ = w.Write([]byte(`{"errcode":0}`))
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer upstream.Close()
	svc := New(Deps{Jobs: NewRepository(db, testdb.IDGen(t, db, "official_fan", "official_fan_tag", "official_fan_log")), Wx: wxopen.NewClient(wxopen.WithBaseURL(upstream.URL)), Tokens: publishTestAccount{}})
	if err := svc.SyncFans(ctx, scope); err != nil {
		t.Fatal(err)
	}
	summary, err := svc.FanSummary(ctx, scope)
	if err != nil || summary.Active != 101 {
		t.Fatal(summary, err)
	}
	other := access
	other.Binding = "different"
	if summary, err = svc.FanSummary(provider.WithAccess(ctx, other), scope); err != nil || summary.Active != 0 || summary.Added != 0 || summary.Lost != 0 {
		t.Fatal("foreign summary", summary, err)
	}
	logs, err := svc.FanLogs(ctx, scope)
	if err != nil || len(logs) != 1 || logs[0].Kind != "scheduled" {
		t.Errorf("expected one completed sync: %v %v", logs, err)
	}
	if _, err := svc.ChangeFans(ctx, scope, FanChange{Action: "create", Side: "local", Name: "local"}); err != nil {
		t.Fatal(err)
	}
	tags, err := svc.FanTags(ctx, scope, false)
	if err != nil || len(tags) != 2 {
		t.Fatal(tags, err)
	}
	local := tags[1].ID
	if _, err = svc.ChangeFans(ctx, scope, FanChange{Action: "add", Tags: []string{local}, OpenIDs: roster[:100]}); err != nil {
		t.Fatal(err)
	}
	cmd := FanChange{Action: "preview", ID: local, Side: "local", Target: tags[0].ID}
	preview, err := svc.ChangeFans(ctx, scope, cmd)
	if err != nil || preview.Total != 100 {
		t.Fatal(preview, err)
	}
	cmd.Action = "link"
	cmd.Revision = preview.Revision
	if _, err = svc.ChangeFans(ctx, scope, cmd); err == nil {
		t.Fatal("expected partial failure")
	}
	tags, err = svc.FanTags(ctx, scope, false)
	if err != nil || len(tags) != 1 || tags[0].Pending != 3 || tags[0].Count != 100 || tags[0].Actual != 97 || tags[0].Name != "online" {
		t.Fatal(tags, err)
	}
	wxMembers, e := svc.Fans(ctx, scope, FanFilter{WX: local, All: true, Offset: 10})
	if e != nil || wxMembers.Total != 97 || len(wxMembers.Items) != 10 || len(wxMembers.OpenIDs) != 97 {
		t.Errorf("incorrect remote count %d %v", wxMembers.Total, e)
	}
	a := Audience{Kind: "tag", TagID: "4"}
	if _, _, err = svc.ResolveAudience(ctx, scope, a); err == nil {
		t.Fatal("partial tag allowed")
	}
	if _, err = svc.ChangeFans(ctx, scope, FanChange{Action: "retry", ID: local, Side: "local"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if !slices.Equal(sizes, []int{50, 50, 3}) {
		t.Error("retry sizes", sizes)
	}
	mu.Unlock()
	if wx, _, e := svc.ResolveAudience(ctx, scope, a); e != nil || wx != "4" {
		t.Fatal(wx, e)
	}
	msg := &callback.Message{Event: "unsubscribe", FromUserName: roster[0], Raw: []byte(fmt.Sprintf("<xml><CreateTime>%d</CreateTime></xml>", time.Now().Unix()))}
	for range 2 {
		if err = svc.HandleFanEvent(ctx, scope, msg); err != nil {
			t.Fatal(err)
		}
	}
	page, err := svc.Fans(ctx, scope, FanFilter{Status: "off"})
	if err != nil || page.Lost != 1 || page.Active != 100 || page.Total != 1 || page.Items[0].OpenID != "" || page.Items[0].Followed != 0 {
		t.Fatal(page, err)
	}
	if n, e := svc.FanEstimate(ctx, scope, a); e != nil || n != 99 {
		t.Fatal(n, e)
	}
	msg.Event = "subscribe"
	if err = svc.HandleFanEvent(ctx, scope, msg); err != nil {
		t.Fatal(err)
	}
	if n, e := svc.FanEstimate(ctx, scope, Audience{Kind: "all"}); e != nil || n != 100 {
		t.Errorf("stale subscribe restored a fan %d %v", n, e)
	}
	// A timeout can hide an actual success. Discard should reflect WeChat.
	mu.Lock()
	sizes = nil
	mu.Unlock()
	if _, err = svc.ChangeFans(ctx, scope, FanChange{Action: "remove", Tags: []string{local}, OpenIDs: []string{roster[1]}}); err == nil {
		t.Fatal("expected unresolved removal")
	}
	mu.Lock()
	delete(tagged, roster[1])
	mu.Unlock()
	if _, err = svc.ChangeFans(ctx, scope, FanChange{Action: "discard", ID: local, Side: "local"}); err != nil {
		t.Fatal(err)
	}
	if n, e := svc.FanEstimate(ctx, scope, a); e != nil || n != 98 {
		t.Errorf("discard missed remote change %d %v", n, e)
	}
	access.Binding = "new"
	if n, e := svc.FanEstimate(provider.WithAccess(ctx, access), scope, Audience{Kind: "all"}); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestFanSubscriptionChanges(t *testing.T) {
	db := testdb.Open(t)
	repo := NewRepository(db, testdb.IDGen(t, db, "official_fan", "official_fan_tag", "official_fan_log", "official_publish_job"))
	at := time.Now().Unix() - 5
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/user/get":
			_, _ = fmt.Fprint(w, `{"count":1,"total":1,"data":{"openid":["person"]}}`)
		case "/cgi-bin/user/info/batchget":
			_, _ = fmt.Fprintf(w, `{"user_info_list":[{"openid":"person","subscribe":1,"subscribe_time":%d,"tagid_list":[]}]}`, at)
		case "/cgi-bin/tags/get":
			_, _ = fmt.Fprint(w, `{"tags":[]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer wx.Close()
	svc := New(Deps{Jobs: repo, Wx: wxopen.NewClient(wxopen.WithBaseURL(wx.URL)), Tokens: publishTestAccount{}})
	for _, mode := range []string{"event", "sync", "stale", "during-pull"} {
		t.Run(mode, func(t *testing.T) {
			scope := Scope{AppID: "wx" + rand.Text(), TenantID: 8762}
			ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: scope.TenantID, AppID: scope.AppID, Binding: "owner", Verified: true, FuncIDs: []int{2}})
			event := func(kind string, ts int64) {
				t.Helper()
				if err := svc.HandleFanEvent(ctx, scope, &callback.Message{Event: kind, FromUserName: "person", Raw: []byte(fmt.Sprintf("<xml><CreateTime>%d</CreateTime></xml>", ts))}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "during-pull" {
				scope.Recheck = func(context.Context) error { event("subscribe", at+1); event("unsubscribe", at+2); return nil }
				if err := svc.SyncFans(ctx, scope); err == nil {
					t.Error("stale snapshot accepted")
				}
				if fans, err := listFans(ctx, db, scope, false); err != nil || len(fans) != 0 {
					t.Fatal("unsubscribed fan revived", fans, err)
				}
				return
			}
			prior := at - 1
			if mode == "stale" {
				prior = at + 1
			}
			event("subscribe", prior)
			if _, err := svc.ChangeFans(ctx, scope, FanChange{Action: "create", Side: "local", Name: "local"}); err != nil {
				t.Fatal(err)
			}
			tags, err := svc.FanTags(ctx, scope, false)
			if err != nil || len(tags) != 1 {
				t.Fatal(tags, err)
			}
			if _, err = svc.ChangeFans(ctx, scope, FanChange{Action: "edit", OpenIDs: []string{"person"}, Remark: "old", Tags: []string{tags[0].ID}}); err != nil {
				t.Fatal(err)
			}
			job := PublishJob{tenantID: scope.TenantID, appID: scope.AppID, MediaID: "draft", SubmittedAt: time.Now(), Status: "pending", private: taskData{Binding: "owner", Audience: Audience{Kind: "openids", OpenIDs: []string{"person", "other"}}}}
			if err = repo.create(ctx, &job); err != nil {
				t.Fatal(err)
			}
			current := func() Fan {
				t.Helper()
				page, e := svc.Fans(ctx, scope, FanFilter{})
				if e != nil || len(page.Items) != 1 {
					t.Fatal(page, e)
				}
				return page.Items[0]
			}
			old := current()
			event("subscribe", prior)
			event("subscribe", prior-1)
			if f := current(); f.ID != old.ID || f.Remark != "old" {
				t.Fatal("duplicate changed identity", f)
			}
			if mode == "event" {
				event("subscribe", at)
			} else if err = svc.SyncFans(ctx, scope); err != nil {
				t.Fatal(err)
			}
			f := current()
			if mode == "stale" {
				if f.ID != old.ID || f.Followed != prior || f.Remark != "old" || len(f.Tags) != 1 {
					t.Fatal("stale profile overwrote subscription", f)
				}
				return
			}
			if f.ID == old.ID || f.Followed != at || f.Remark != "" || len(f.Tags) != 0 {
				t.Fatal("retained previous subscription", f)
			}
			event("subscribe", at)
			event("unsubscribe", prior)
			if current().ID != f.ID {
				t.Fatal("out-of-order event overrode new subscription")
			}
			saved, err := repo.get(ctx, scope, job.ID)
			if err != nil || !slices.Equal(saved.private.Audience.OpenIDs, []string{"other"}) {
				t.Fatal("retained old pending recipient", saved.private.Audience, err)
			}
		})
	}
}
