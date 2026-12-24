package officialcontent

import (
	"context"
	"errors"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

// Only the provider can advance execution. Reads reconcile the local article link.
func (j ImageJobs) refresh(ctx context.Context, s Scope, job ImageJob) (ImageJob, error) {
	if job.State != "" && !job.BillingPending {
		return job, nil
	}
	result, err := j.provider.query(ctx, s, job.actorID, job.remoteID, job.requestID)
	if job.State == "succeeded" && job.AssetID != 0 && errors.Is(err, provider.ErrUnavailable) {
		return job, nil
	}
	if err != nil {
		return ImageJob{}, err
	}
	return j.apply(ctx, s, job, result)
}
