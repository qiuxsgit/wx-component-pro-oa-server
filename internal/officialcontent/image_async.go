package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
)

func (j ImageJobs) submitToAPIs(scope Scope, job ImageJob, run imageRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	task, err := j.SubmitToAPIs(ctx, run)
	writeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), imageJobWriteTimeout)
	defer stop()
	if err != nil {
		status := "unknown"
		if errors.Is(err, oaedit.ErrToAPIsSubmissionRejected) {
			status = "failed"
		}
		if recordErr := j.Content.Jobs.markAsyncSubmissionFailure(writeCtx, scope, job, status, safeImageError(err)); recordErr != nil {
			slog.ErrorContext(writeCtx, "记录生图提交失败状态失败", "job_id", job.ID)
		} else if _, settleErr := j.Get(writeCtx, scope, job.ID); settleErr != nil {
			slog.ErrorContext(writeCtx, "结算生图提交失败任务失败", "job_id", job.ID)
		}
		return
	}
	if err := j.Content.Jobs.updateAsyncSubmission(writeCtx, job.ID, task); err != nil {
		if recordErr := j.Content.Jobs.markAsyncSubmissionFailure(writeCtx, scope, job, "unknown", "提交结果写回失败，请核对上游任务"); recordErr != nil {
			slog.ErrorContext(writeCtx, "记录生图提交结果失败", "job_id", job.ID)
		}
	}
}

func safeImageError(err error) string {
	if errors.Is(err, oaedit.ErrToAPIsSubmissionRejected) {
		return "上游拒绝了图片生成请求"
	}
	if errors.Is(err, oaedit.ErrToAPIsSubmissionUnknown) {
		return "图片生成提交结果待核对"
	}
	return "图片生成提交失败，请重试"
}

func (r *Repository) markAsyncSubmissionFailure(ctx context.Context, scope Scope, job ImageJob, status, message string) error {
	disposition := aicredit.ImageReview
	if status == "failed" {
		disposition = aicredit.ImageRelease
	}
	payload, err := json.Marshal(aicredit.ImageFinish{WorkspaceID: scope.TenantID, EntryID: job.creditID, Disposition: disposition})
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `UPDATE official_image_job_attempt a
		JOIN official_image_job_toapis t ON t.attempt_id=a.id
		JOIN official_image_job j ON j.id=a.image_job_id
		SET a.status=?,a.failure_message=?,j.state='settling',j.failure=?,j.settlement=?
		WHERE j.id=? AND j.tenant_id=? AND j.appid=? AND j.state='running' AND a.status='pending' AND t.task_id IS NULL`,
		status, message, message, payload, job.ID, scope.TenantID, scope.AppID)
	return err
}

func imageResultURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}
