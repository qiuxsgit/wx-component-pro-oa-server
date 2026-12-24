package officialcontent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type checkCreator func(context.Context, int64, int64, string, string) (provider.Access, error)

// A versioned write to submitting, not the timer, grants the right to send.
func (s *Service) runDue(ctx context.Context, access checkCreator) error {
	now := time.Now().UTC()
	rows, err := s.Jobs.db.QueryContext(ctx, "SELECT "+jobColumns+` FROM official_publish_job
 WHERE active_draft_hash IS NOT NULL AND status IN ('pending','processing','submitting')
 AND payload->>'$._task.NextAt' <= IF(status='submitting',?,?)
 ORDER BY payload->>'$._task.NextAt',id LIMIT 40`, now.Add(-publishLease).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // checked with Rows.Err
	jobs := []PublishJob{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return err
		}
		jobs = append(jobs, j)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for group := range slices.Chunk(jobs, 4) {
		var wg sync.WaitGroup
		for _, j := range group {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			wg.Go(func() {
				run, done := context.WithTimeout(ctx, 50*time.Second)
				defer done()
				if err := s.runOne(run, access, j); err != nil && !errors.Is(err, ErrPublishRace) {
					slog.Warn("发布任务核对失败", "job_id", j.ID, "status", j.Status)
				}
			})
		}
		wg.Wait()
	}
	return nil
}

func (s *Service) runOne(ctx context.Context, access checkCreator, j PublishJob) error {
	if j.Status == "submitting" {
		_, err := s.ageJob(ctx, j)
		return err
	}
	a, err := access(ctx, j.tenantID, j.private.UserID, j.appID, j.private.Binding)
	if err != nil {
		if j.Status == "pending" && errors.Is(err, provider.ErrForbidden) {
			j.pause(deliveryReason(err))
		} else {
			j.pollLater()
		}
		_, err = s.persist(ctx, j)
		return err
	}
	ctx = provider.WithAccess(ctx, a)
	scope := Scope{TenantID: j.tenantID, AppID: j.appID, Recheck: func(ctx context.Context) error {
		if j.private.MCP != nil {
			if err := j.private.MCP.Check(ctx, a.Client); err != nil {
				return err
			}
		}
		if j.private.Audience.list() {
			if err := a.Check(ctx, "oa.fans.view"); err != nil {
				return err
			}
		}
		return a.Check(ctx, j.permission())
	}}
	if j.Status == "pending" {
		_, err = s.executePublication(ctx, scope, j)
		return err
	}
	// Claim the next poll window without ever resending a processing task.
	j.pollLater()
	j, err = s.persist(ctx, j)
	if err != nil {
		return err
	}
	_, err = s.RefreshPublishJob(ctx, scope, j.ID)
	return err
}

func (s *Service) RunPublishing(ctx context.Context, c *provider.Client) {
	go s.dailyUpdates(ctx, c)
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		if err := s.runDue(ctx, c.TaskAccess); err != nil && ctx.Err() == nil {
			slog.Warn("读取到期发布任务失败", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) dailyUpdates(ctx context.Context, c *provider.Client) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		after := ""
		for ctx.Err() == nil {
			accounts, err := c.SyncAccounts(ctx, after)
			if err != nil {
				slog.Warn("读取公众号同步范围失败")
				break
			}
			if len(accounts) == 0 {
				break
			}
			for _, item := range accounts {
				if ctx.Err() != nil {
					return
				}
				if err = s.syncAccount(ctx, c, item); err != nil {
					slog.Warn("更新公众号资料失败", "appid", item.AppID)
				}
			}
			after = accounts[len(accounts)-1].AppID
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) syncAccount(ctx context.Context, c *provider.Client, item provider.SyncAccount) error {
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	today := now.Format(time.DateOnly)
	scope := Scope{TenantID: item.TenantID, AppID: item.AppID}
	ctx = provider.WithAccess(ctx, provider.Access{Binding: item.Binding})
	if err := s.TrackAccount(ctx, scope); err != nil {
		return err
	}
	args := fanArgs(ctx, scope)
	var fans, stats bool
	err := s.Jobs.db.QueryRowContext(ctx, `SELECT synced_fans IS NULL OR synced_fans<?,synced_stats IS NULL OR synced_stats<? FROM official_mass_settings WHERE `+fanWhere, append([]any{today, today}, args...)...).Scan(&fans, &stats)
	stats = stats && now.Hour() >= 8
	if err != nil || !fans && !stats {
		return err
	}
	access, err := c.AccountAccess(ctx, item.TenantID, item.AppID, item.Binding)
	if err != nil {
		return err
	}
	ctx = provider.WithAccess(ctx, access)
	var syncErr error
	if fans {
		if fanAuthorized(access) && access.Verified {
			run, cancel := context.WithTimeout(ctx, 30*time.Minute)
			syncErr = s.SyncFans(run, scope)
			cancel()
		}
		if syncErr == nil {
			_, syncErr = s.Jobs.db.ExecContext(ctx, "UPDATE official_mass_settings SET synced_fans=? WHERE "+fanWhere, append([]any{today}, args...)...)
		}
	}
	if stats {
		if analyticsBlocked(access) == "" {
			err = s.SyncAnalytics(ctx, scope)
		}
		if err == nil {
			_, err = s.Jobs.db.ExecContext(ctx, "UPDATE official_mass_settings SET synced_stats=? WHERE "+fanWhere, append([]any{today}, args...)...)
		}
	}
	return errors.Join(syncErr, err)
}
