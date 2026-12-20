//go:build integration

package officialcontent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
)

func TestAsyncImagePersistsBeforeSubmission(t *testing.T) {
	jobs, scope, in, _, _ := setupImageJob(t, true, nil, nil)
	db := jobs.Content.Jobs.db
	ids := testdb.IDGen(t, db, "official_image_job", "official_image_job_request", "official_image_job_attempt", "official_image_job_toapis",
		"official_draft_asset", "official_image_job_webhook_event")
	jobs.Content.Jobs = NewRepository(db, ids)
	const actorID = 701
	const callback = "https://open.example.com/callback/toapis"
	const taskID = "tsk_image_before_writeback"
	t.Cleanup(func() {
		testdb.Exec(t, db, `DELETE FROM official_image_job_webhook_event WHERE event_id='evt_image_before_writeback'`)
		testdb.Exec(t, db, `DELETE x FROM official_image_job_toapis x JOIN official_image_job_attempt a ON a.id=x.attempt_id JOIN official_image_job j ON j.id=a.image_job_id WHERE j.tenant_id=? AND j.appid=?`, scope.TenantID, scope.AppID)
		for _, table := range []string{"official_image_job_request", "official_image_job_attempt"} {
			testdb.Exec(t, db, `DELETE x FROM `+table+` x JOIN official_image_job j ON j.id=x.image_job_id WHERE j.tenant_id=? AND j.appid=?`, scope.TenantID, scope.AppID)
		}
	})
	jobs.Model = func(context.Context) (oaedit.SelectedImageModel, error) {
		return oaedit.SelectedImageModel{ID: 3, Name: "fixture", Model: "test", Platform: "toapis", ProviderID: 1, BaseURL: "https://example.com", Digest: make([]byte, 32), CallbackURL: callback, Fragments: map[string]string{"image_cover": "configured"}, Spec: oaedit.ImageSpec{Width: 2, Height: 3}, Meter: oaedit.ImageCount}, nil
	}
	var submitted atomic.Int64
	task := oaedit.ToAPIsImageTask{ID: taskID, State: "completed", BillingStatus: "settled", ResultURL: "https://example.com/result.png", Usage: json.RawMessage(`{"charge_type":"per_request","requests":1}`)}
	jobs.QueryToAPIs = func(context.Context, imageRun) (oaedit.ToAPIsImageTask, error) {
		return oaedit.ToAPIsImageTask{}, fmt.Errorf("the verified receipt should win over polling")
	}
	jobs.SubmitToAPIs = func(ctx context.Context, request imageRun) (oaedit.ToAPIsImageTask, error) {
		submitted.Add(1)
		var prompt, savedCallback string
		var external sql.NullString
		var held int64
		err := db.QueryRowContext(ctx, `SELECT r.prompt,x.task_id,j.frozen_points,x.callback_url FROM official_image_job j
		 JOIN official_image_job_request r ON r.image_job_id=j.id JOIN official_image_job_attempt a ON a.active_job_id=j.id
		 JOIN official_image_job_toapis x ON x.attempt_id=a.id
		 WHERE j.tenant_id=? AND j.request_key=?`, scope.TenantID, in.RequestID).Scan(&prompt, &external, &held, &savedCallback)
		if request.Model.CallbackURL != callback || savedCallback != callback {
			t.Errorf("callback sent=%q stored=%q, want %q", request.Model.CallbackURL, savedCallback, callback)
		}
		if err != nil || !strings.HasSuffix(prompt, "\n\n"+in.Prompt) || request.Prompt != prompt || external.Valid || held != *in.Points {
			t.Errorf("unexpected pre-submit snapshot: prompt=%q sent=%q task=%v held=%d error=%v", prompt, request.Prompt, external, held, err)
		}
		for range 2 {
			if err := jobs.ReceiveToAPIsWebhook(ctx, 1, "evt_image_before_writeback", task); err != nil {
				return oaedit.ToAPIsImageTask{}, err
			}
		}
		return oaedit.ToAPIsImageTask{ID: taskID, State: "pending"}, nil
	}
	job, err := jobs.Start(t.Context(), scope, actorID, in)
	if err != nil {
		t.Fatal(err)
	}
	var attemptID int64
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		err := db.QueryRow(`SELECT attempt_id FROM official_image_job_toapis WHERE task_id=?`, taskID).Scan(&attemptID)
		if err == nil {
			break
		}
		if err != sql.ErrNoRows || time.Now().After(deadline) {
			t.Fatalf("task write-back: %v", err)
		}
	}
	duplicate, err := jobs.Start(t.Context(), scope, actorID, in)
	if err != nil || duplicate.ID != job.ID || submitted.Load() != 1 {
		t.Fatalf("duplicate job=%+v submits=%d err=%v", duplicate, submitted.Load(), err)
	}
	testdb.Exec(t, db, `UPDATE official_image_job SET deadline_at=DATE_SUB(NOW(), INTERVAL 1 SECOND) WHERE id=?`, job.ID)
	pending, err := jobs.Get(t.Context(), scope, job.ID)
	if err != nil || pending.State != imageRunning {
		t.Fatalf("expired async job=%+v err=%v", pending, err)
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	var downloads atomic.Int64
	jobs.DownloadToAPIs = func(ctx context.Context, _ string) ([]byte, error) {
		if downloads.Add(1) != 1 {
			return nil, fmt.Errorf("duplicate image download")
		}
		close(entered)
		select {
		case <-resume:
			return pic.Bytes(), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	testdb.Exec(t, db, `UPDATE official_image_job_attempt SET next_poll_at=NOW(3) WHERE id=?`, attemptID)
	done := make(chan error, 1)
	go func() {
		stats, err := jobs.Reconcile(t.Context(), 5)
		if err == nil && stats.Succeeded != 1 {
			err = fmt.Errorf("image reconciliation: %+v", stats)
		}
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("failed before download: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("download did not start")
	}
	err = jobs.ApplyToAPIsResult(t.Context(), attemptID, task)
	close(resume)
	if firstErr := <-done; err != nil || firstErr != nil {
		t.Fatalf("concurrent results: %v / %v", firstErr, err)
	}
	result, err := jobs.Get(t.Context(), scope, job.ID)
	if err != nil || result.State != imageSucceeded || result.AssetID == 0 || result.ChargedPoints != *in.Points || downloads.Load() != 1 {
		t.Fatalf("result=%+v downloads=%d err=%v", result, downloads.Load(), err)
	}
}
