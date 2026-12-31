package officialcontent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestOverduePublicationRevoked(t *testing.T) {
	s, scope, d := platformPublishFixture(t, `{"publish_status":0}`)
	remote, err := s.GetDraft(t.Context(), scope.AppID, d.WechatMediaID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := provider.WithAccess(t.Context(), provider.Access{UserID: 42, Binding: "v1", Verified: true, FuncIDs: []int{7, 11}, Permissions: []string{"oa.publish"}})
	when := time.Now().Add(24 * time.Hour).Truncate(5 * time.Minute)
	j, err := s.StartPublication(ctx, scope, PublishInput{MediaID: d.WechatMediaID, Revision: remote.Revision, ScheduledAt: &when})
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	j.private.NextAt = &past
	if _, err = s.persist(ctx, j); err != nil {
		t.Fatal(err)
	}
	err = s.runDue(ctx, func(context.Context, int64, int64, string, string) (provider.Access, error) {
		return provider.Access{}, provider.ErrForbidden
	})
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.GetPublishJob(ctx, scope, j.ID)
	if err != nil || current.Status != "paused" || current.ExecutedAt != nil {
		t.Fatal(current, err)
	}
}

func TestOverdueTwoWorkersOnlySubmitOnce(t *testing.T) {
	s, scope, d := platformPublishFixture(t, `{"publish_status":0}`)
	remote, err := s.GetDraft(t.Context(), scope.AppID, d.WechatMediaID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := provider.WithAccess(t.Context(), provider.Access{UserID: 42, Binding: "bound", Verified: true, FuncIDs: []int{7, 11}, Permissions: []string{"oa.publish"}})
	when := time.Now().Add(time.Hour).Truncate(5 * time.Minute)
	in := PublishInput{Mode: "publish", MediaID: d.WechatMediaID, Revision: remote.Revision, ScheduledAt: &when}
	j, err := s.StartPublication(ctx, scope, in)
	if err != nil {
		t.Fatal(err)
	}
	later := when.Add(time.Hour)
	if _, err = s.ControlPublication(ctx, scope, j.ID, JobControl{Action: "reschedule", Version: 0, ScheduledAt: &later}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ControlPublication(ctx, scope, j.ID, JobControl{Action: "cancel", Version: 0}); err != ErrPublishRace {
		t.Fatal("stale cancel", err)
	}
	if _, err = s.ControlPublication(ctx, scope, j.ID, JobControl{Action: "cancel", Version: 1}); err != nil {
		t.Fatal(err)
	}
	j, err = s.StartPublication(ctx, scope, in)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	j.private.NextAt = &past
	j, err = s.persist(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	var submissions atomic.Int32
	old := s.Wx
	draftServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: remote.Articles})
		case "/cgi-bin/freepublish/submit":
			submissions.Add(1)
			_, _ = fmt.Fprint(w, `{"publish_id":"5500"}`)
		case "/cgi-bin/freepublish/get":
			_, _ = fmt.Fprint(w, `{"publish_status":0,"article_id":"accepted"}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer draftServer.Close()
	s.Wx = wxopen.NewClient(wxopen.WithBaseURL(draftServer.URL))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/oa/task-access" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected session")
		}
		_, _ = fmt.Fprint(w, `{"code":200,"data":{"operator_id":"42","binding":"bound","func_ids":[7,11],"verified":true,"permissions":["oa.publish"]}}`)
	}))
	defer upstream.Close()
	client, err := provider.New(upstream.URL, "ak_test", "unit-test")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := s.runDue(t.Context(), client.TaskAccess); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	s.Wx = old
	result, err := s.GetPublishJob(ctx, scope, j.ID)
	if err != nil || result.Status != "succeeded" || submissions.Load() != 1 {
		t.Fatalf("status=%s calls=%d err=%v", result.Status, submissions.Load(), err)
	}
}
