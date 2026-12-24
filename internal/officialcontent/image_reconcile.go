package officialcontent

import (
	"context"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

// Concurrent history and detail reads must publish the same asset.
func (r *Repository) finishImageLink(ctx context.Context, s Scope, job ImageJob, remoteID int64, asset DraftAsset) (ImageJob, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return ImageJob{}, err
	}
	defer tx.Rollback() //nolint:errcheck // closed by commit on success
	current, err := scanImageJob(tx.QueryRowContext(ctx, "SELECT "+imageJobColumns+" FROM official_image_link WHERE id=? AND tenant_id=? AND appid=? AND ownership_binding=? FOR UPDATE", job.ID, s.TenantID, s.AppID, provider.Current(ctx).Binding))
	if err != nil {
		return ImageJob{}, err
	}
	if current.remoteID != 0 && current.remoteID != remoteID {
		return ImageJob{}, ErrNotFound
	}
	if current.State != "" && !current.BillingPending {
		return current, nil
	}
	job.AssetID = current.AssetID
	if job.State == "succeeded" && job.AssetID == 0 {
		if err := r.insertDraftAssetWith(ctx, tx, s, &asset); err != nil {
			return ImageJob{}, err
		}
		job.AssetID = asset.ID
	}
	_, err = tx.ExecContext(ctx, `UPDATE official_image_link SET job_id=?,asset_id=?,final_state=?,charged_points=?,billing_pending=?,failure=? WHERE id=?`, remoteID, job.AssetID, job.State, job.ChargedPoints, job.BillingPending, job.Failure, job.ID)
	if err != nil {
		return ImageJob{}, err
	}
	return job, tx.Commit()
}
