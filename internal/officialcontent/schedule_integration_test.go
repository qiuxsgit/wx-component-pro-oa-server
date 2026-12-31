package officialcontent

import (
	"errors"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestScheduleEditsAndLock(t *testing.T) {
	s, scope, d := platformPublishFixture(t, `{"publish_status":0,"article_id":"id"}`)
	ctx := provider.WithAccess(t.Context(), provider.Access{UserID: 25, Binding: "bound", Verified: true, FuncIDs: []int{7, 11}, Permissions: []string{"oa.publish"}})
	remote, err := s.GetDraft(ctx, scope.AppID, d.WechatMediaID)
	if err != nil {
		t.Fatal(err)
	}
	d.Articles[0].Title = "较新的草稿"
	updated, err := updateTestTitle(ctx, s, scope, d, 0, d.Articles[0].Title)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(time.Hour).Truncate(5 * time.Minute)
	in := PublishInput{MediaID: remote.MediaID, Revision: remote.Revision, Mode: "publish", ScheduledAt: &when}
	if _, err = s.StartPublication(ctx, scope, in); err == nil {
		t.Fatal("missing version confirmation accepted")
	}
	in.ConfirmedRevision = updated.Revision
	denied := provider.WithAccess(t.Context(), provider.Access{UserID: 25, Binding: "bound", FuncIDs: []int{7, 11}, Permissions: []string{"oa.publish"}})
	if _, err = s.StartPublication(denied, scope, in); !errors.Is(err, ErrPermission) {
		t.Fatal("unverified publisher accepted", err)
	}
	job, err := s.StartPublication(ctx, scope, in)
	if err != nil || job.Status != "pending" {
		t.Fatal(job, err)
	}
	offGrid := when.Add(time.Minute)
	if _, err = s.ControlPublication(ctx, scope, job.ID, JobControl{Action: "reschedule", Version: job.Version, ScheduledAt: &offGrid}); err != invalidSchedule {
		t.Fatal("off-grid reschedule", err)
	}
	if err = s.checkDraftIdle(ctx, scope.AppID, d.WechatMediaID); !errors.Is(err, ErrDraftBusy) {
		t.Fatal(err)
	}
	updated.Articles[0].Title = "又一版"
	updated, err = updateTestTitle(ctx, s, scope, updated, 0, updated.Articles[0].Title)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.PushPlatformDraft(ctx, scope, d.ID, updated.Revision); !errors.Is(err, ErrDraftBusy) {
		t.Fatal(err)
	}
	job, err = s.ControlPublication(ctx, scope, job.ID, JobControl{Action: "run", Version: job.Version})
	if err != nil {
		t.Fatal(err)
	}
	job, err = s.executePublication(ctx, scope, job)
	if err != nil || job.Status != "succeeded" {
		t.Fatalf("published=%+v %v", job, err)
	}
	after, err := s.GetPlatformDraft(ctx, scope, d.ID)
	if err != nil || after.Locked || after.Revision != updated.Revision || after.WechatState != "published" {
		t.Fatal(after, err)
	}
}
