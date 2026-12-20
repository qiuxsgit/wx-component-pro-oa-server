package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
)

func (r *Repository) insertAsyncImage(ctx context.Context, scope Scope, actorID int64, key string, job *ImageJob, model oaedit.SelectedImageModel) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // Closed by commit.
	if err := r.insertImageJob(ctx, tx, scope, actorID, key, job); err != nil {
		return err
	}
	requestID, err := r.ids.Next(ctx, "official_image_job_request")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO official_image_job_request
		(id,image_job_id,prompt,width,height,quality,run_key,anchor) VALUES (?,?,?,?,?,?,?,?)`,
		requestID, job.ID, job.prompt, model.Spec.Width, model.Spec.Height, model.Spec.Quality, "", ""); err != nil {
		return err
	}
	attemptID, err := r.ids.Next(ctx, "official_image_job_attempt")
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO official_image_job_attempt
		(id,image_job_id,provider_id,provider_name,platform,model,model_name,base_url,api_key_sha256,status,active_job_id,next_poll_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, attemptID, job.ID, model.ProviderID, model.ProviderName, model.Platform,
		model.Model, model.Name, model.BaseURL, model.Digest, "pending", job.ID, time.Now().UTC()); err != nil {
		return err
	}
	toapisID, err := r.ids.Next(ctx, "official_image_job_toapis")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO official_image_job_toapis
		(id,attempt_id,callback_url,toapis_status,download_status) VALUES (?,?,?,?,?)`,
		toapisID, attemptID, model.CallbackURL, "pending", "")
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) updateAsyncSubmission(ctx context.Context, jobID int64, task oaedit.ToAPIsImageTask) error {
	result, err := r.db.ExecContext(ctx, `UPDATE official_image_job_attempt a
		JOIN official_image_job_toapis t ON t.attempt_id=a.id
		SET a.status=?,a.submitted_at=NOW(3),a.next_poll_at=DATE_ADD(NOW(3),INTERVAL 60 SECOND),
			t.task_id=?,t.toapis_status=?,t.toapis_created_at=FROM_UNIXTIME(NULLIF(?,0))
		WHERE a.image_job_id=? AND a.status='pending' AND t.task_id IS NULL`,
		"submitted", task.ID, task.State, task.CreatedAt, jobID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 2 { // Both joined rows change: status and task ID.
		return fmt.Errorf("officialcontent: async submission state changed")
	}
	return nil
}

func (r *Repository) asyncByAttempt(ctx context.Context, attemptID int64) (ImageJob, int64, string, error) {
	var job ImageJob
	var tenantID int64
	var appID string
	var raw []byte
	err := r.db.QueryRowContext(ctx, `SELECT j.id,j.draft_id,j.article_id,j.purpose,j.state,j.asset_id,j.frozen_points,j.charged_points,
		j.billing_pending,j.failure,j.fingerprint,j.credit_id,j.deadline_at,j.settlement,j.tenant_id,j.appid
		FROM official_image_job j JOIN official_image_job_attempt a ON a.image_job_id=j.id WHERE a.id=?`, attemptID).
		Scan(&job.ID, &job.DraftID, &job.ArticleID, &job.Purpose, &job.State, &job.AssetID, &job.FrozenPoints, &job.ChargedPoints,
			&job.BillingPending, &job.Failure, &job.fingerprint, &job.creditID, &job.deadline, &raw, &tenantID, &appID)
	if err == sql.ErrNoRows {
		return ImageJob{}, 0, "", ErrNotFound
	}
	if err != nil {
		return ImageJob{}, 0, "", err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &job.settlement); err != nil {
			return ImageJob{}, 0, "", err
		}
	}
	return job, tenantID, appID, nil
}
