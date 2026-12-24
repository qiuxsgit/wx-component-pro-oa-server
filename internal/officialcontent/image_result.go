package officialcontent

import (
	"context"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func (j ImageJobs) apply(ctx context.Context, s Scope, job ImageJob, result imageResult) (ImageJob, error) {
	if result.ID <= 0 || job.remoteID != 0 && job.remoteID != result.ID {
		return ImageJob{}, ErrNotFound
	}
	job.State, job.FrozenPoints, job.ChargedPoints = result.State, result.FrozenPoints, result.ChargedPoints
	job.Failure, job.BillingPending = result.Failure, result.BillingPending
	r := j.Content.Jobs
	var asset DraftAsset
	switch result.State {
	case "running", "settling":
		if job.remoteID == 0 {
			_, err := r.db.ExecContext(ctx, "UPDATE official_image_link SET job_id=? WHERE id=? AND tenant_id=? AND appid=? AND ownership_binding=? AND job_id=0", result.ID, job.ID, s.TenantID, s.AppID, provider.Current(ctx).Binding)
			if err != nil {
				return ImageJob{}, err
			}
		}
		return job, nil
	case "succeeded":
		if job.AssetID == 0 {
			if err := s.Recheck(ctx); err != nil {
				return ImageJob{}, err
			}
			var err error
			asset, err = draftAssetFromFile(result.File)
			if err != nil {
				return ImageJob{}, err
			}
			// A completed job can outlive the active storage configuration.
			// Verify its source and workspace without downloading the image.
			if job.Purpose == "cover" {
				job.FetchURL, err = j.Content.Storage.FetchURL(ctx, asset.FileID)
			} else {
				_, err = j.Content.Storage.PreviewURL(ctx, asset.FileID)
			}
			if err != nil {
				return ImageJob{}, err
			}
		}
	case "failed":
	default:
		return ImageJob{}, provider.ErrUnavailable
	}
	return r.finishImageLink(ctx, s, job, result.ID, asset)
}
