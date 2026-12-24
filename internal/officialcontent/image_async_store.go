package officialcontent

import (
	"context"
	"database/sql"
	"errors"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

const imageJobColumns = "id,draft_id,article_id,purpose,actor_id,request_id,fingerprint,job_id,asset_id,final_state,charged_points,billing_pending,failure"

func scanImageJob(row jobScanner) (ImageJob, error) {
	var j ImageJob
	err := row.Scan(&j.ID, &j.DraftID, &j.ArticleID, &j.Purpose, &j.actorID, &j.requestID, &j.fingerprint, &j.remoteID, &j.AssetID, &j.State, &j.ChargedPoints, &j.BillingPending, &j.Failure)
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

func (r *Repository) insertImageJob(ctx context.Context, s Scope, j *ImageJob) error {
	return r.ids.Insert(ctx, "official_image_link", func(id int64) error {
		j.ID = id
		_, err := r.db.ExecContext(ctx, `INSERT INTO official_image_link
         (id,tenant_id,appid,ownership_binding,actor_id,draft_id,article_id,purpose,request_id,fingerprint)
         VALUES (?,?,?,?,?,?,?,?,?,?)`, id, s.TenantID, s.AppID, provider.Current(ctx).Binding, j.actorID, j.DraftID, j.ArticleID, j.Purpose, j.requestID, j.fingerprint)
		return err
	})
}

func (r *Repository) imageJob(ctx context.Context, s Scope, id int64) (ImageJob, error) {
	return scanImageJob(r.db.QueryRowContext(ctx, "SELECT "+imageJobColumns+" FROM official_image_link WHERE tenant_id=? AND appid=? AND ownership_binding=? AND id=?", s.TenantID, s.AppID, provider.Current(ctx).Binding, id))
}

func (r *Repository) imageJobByKey(ctx context.Context, s Scope, actor int64, key string) (ImageJob, error) {
	return scanImageJob(r.db.QueryRowContext(ctx, "SELECT "+imageJobColumns+" FROM official_image_link WHERE tenant_id=? AND appid=? AND ownership_binding=? AND actor_id=? AND request_id=?", s.TenantID, s.AppID, provider.Current(ctx).Binding, actor, key))
}

func (r *Repository) listImageJobs(ctx context.Context, s Scope, draftID int64, articleID string) ([]ImageJob, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+imageJobColumns+" FROM official_image_link"+
		" WHERE tenant_id=? AND appid=? AND ownership_binding=? AND draft_id=? AND article_id=? ORDER BY id DESC LIMIT 20", s.TenantID, s.AppID, provider.Current(ctx).Binding, draftID, articleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only cursor
	items := make([]ImageJob, 0)
	for rows.Next() {
		job, err := scanImageJob(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, job)
	}
	return items, rows.Err()
}
