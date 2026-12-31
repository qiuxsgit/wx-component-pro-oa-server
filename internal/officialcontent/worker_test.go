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
	t.Run("accepted", func(t *testing.T) { checkExternalSubmission(t, false) })
	t.Run("lost response", func(t *testing.T) { checkExternalSubmission(t, true) })
}

func checkExternalSubmission(t *testing.T, disconnect bool) {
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
			if disconnect {
				panic(http.ErrAbortHandler)
			}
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
	s.ExternalPublishing = true
	var wg sync.WaitGroup
	var claimed, failed atomic.Int32
	for range 2 {
		wg.Go(func() {
			stats, err := s.RunPublishDue(t.Context(), client.TaskAccess)
			claimed.Add(int32(stats.Claimed))
			failed.Add(int32(stats.Failed))
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	s.Wx = old
	result, err := s.GetPublishJob(ctx, scope, j.ID)
	want := "succeeded"
	var wantFailed int32
	if disconnect {
		want = "unknown"
		wantFailed = 1
	}
	retry, retryErr := s.RunPublishDue(ctx, client.TaskAccess)
	if retryErr != nil || retry.Due != 0 || retry.Claimed != 0 {
		t.Fatal(retry, retryErr)
	}
	if err != nil || result.Status != want || submissions.Load() != 1 || claimed.Load() != 1 || failed.Load() != wantFailed {
		t.Fatalf("status=%s calls=%d claimed=%d failed=%d err=%v", result.Status, submissions.Load(), claimed.Load(), failed.Load(), err)
	}
}

func TestExternalDueWindow(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := publishContext(t.Context())
	scope.Recheck = func(context.Context) error { return nil }
	slot := time.Now().UTC().Truncate(5 * time.Minute)
	now := slot.Add(50 * time.Millisecond)
	create := func(name, status string, at time.Time, executed *time.Time) PublishJob {
		t.Helper()
		j := PublishJob{appID: scope.AppID, tenantID: scope.TenantID, MediaID: name, SubmittedAt: slot.Add(-time.Hour), Status: status, Delivery: Delivery{Mode: "publish", ScheduledAt: &at, ExecutedAt: executed}, private: taskData{NextAt: &at}}
		if err := s.Jobs.create(ctx, &j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	for i := range 41 {
		create(fmt.Sprint(i), "pending", slot, nil)
	}
	create("later", "pending", now.Add(time.Nanosecond), nil)
	var calls atomic.Int32
	deny := func(context.Context, int64, int64, string, string) (provider.Access, error) {
		calls.Add(1)
		return provider.Access{}, provider.ErrForbidden
	}
	stats, err := s.runScheduled(ctx, deny, now)
	if err != nil || stats.Mode != "internal" || stats.Due != 41 || stats.Backlog != 41 || calls.Load() != 0 {
		t.Fatal(stats, err)
	}
	s.ExternalPublishing = true
	if err = s.runDue(ctx, deny); err != nil || calls.Load() != 0 {
		t.Fatal(err, calls.Load())
	}
	stats, err = s.runScheduled(ctx, deny, now)
	if err != nil || stats.Mode != "external" || stats.Due != 41 || stats.Claimed != 0 || stats.Failed != 41 || stats.Backlog != 0 || calls.Load() != 41 {
		t.Fatal(stats, err, calls.Load())
	}
	stats, err = s.runScheduled(ctx, deny, now)
	if err != nil || stats.Due != 0 || calls.Load() != 41 {
		t.Fatal(stats, err)
	}
	for _, action := range []string{"run", "resume"} {
		status := "pending"
		if action == "resume" {
			status = "paused"
		}
		j := create(action, status, time.Now().Add(time.Hour), nil)
		if _, err = s.ControlPublication(ctx, scope, j.ID, JobControl{Action: action}); err != nil {
			t.Fatal(err)
		}
	}
	instant := create("instant", "pending", slot, nil)
	instant.ScheduledAt = nil
	if _, err = s.persist(ctx, instant); err != nil {
		t.Fatal(err)
	}
	continued := create("continued", "pending", slot, &slot)
	continued.Mode = "mass"
	continued.private.Cursor = 1
	continued.Batches = []Batch{{Status: "succeeded"}, {Status: "pending"}}
	if _, err = s.persist(ctx, continued); err != nil {
		t.Fatal(err)
	}
	create("poll", "processing", slot, &slot)
	stale := create("expired", "submitting", slot.Add(-time.Hour), &slot)
	create("unresolved", "unknown", slot, &slot)
	if err = s.runDue(ctx, deny); err != nil || calls.Load() != 46 {
		t.Fatal(err, calls.Load())
	}
	j, err := s.Jobs.get(ctx, scope, stale.ID)
	if err != nil || j.Status != "unknown" {
		t.Fatal(j.Status, err)
	}
}
