package officialcontent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type checkCreator func(context.Context, int64, int64, string, string) (provider.Access, error)

type PublishStats struct {
	Mode    string `json:"mode"`
	Due     int    `json:"due"`
	Claimed int    `json:"claimed"`
	Failed  int    `json:"failed"`
	Backlog int    `json:"backlog"`
}

// The UTC timestamp without Z sorts correctly even when RFC3339Nano
// omits trailing zeros (in particular 00Z must precede 00.050Z).
const nextTime = "TRIM(TRAILING 'Z' FROM payload->>'$._task.NextAt')"
const firstScheduled = `(status='pending' AND JSON_CONTAINS_PATH(payload,'one','$.scheduled_at')
 AND NOT JSON_CONTAINS_PATH(payload,'one','$.executed_at','$._task.Manual'))`
const scheduledFrom = " FROM official_publish_job WHERE active_draft_hash IS NOT NULL AND " + firstScheduled + " AND " + nextTime + " <= ?"

func timeKey(t time.Time) string { return strings.TrimSuffix(t.UTC().Format(time.RFC3339Nano), "Z") }

func (s *Service) RunPublishDue(ctx context.Context, access checkCreator) (PublishStats, error) {
	return s.runScheduled(ctx, access, time.Now())
}

func (s *Service) runScheduled(ctx context.Context, access checkCreator, now time.Time) (PublishStats, error) {
	ctx, cancel := context.WithTimeout(ctx, 240*time.Second)
	defer cancel()
	stats := PublishStats{Mode: "internal"}
	if s.ExternalPublishing {
		stats.Mode = "external"
	}
	cutoff := timeKey(now)
	count := func(n *int) error {
		return s.Jobs.db.QueryRowContext(ctx, "SELECT COUNT(*)"+scheduledFrom, cutoff).Scan(n)
	}
	if err := count(&stats.Due); err != nil {
		return stats, err
	}
	if !s.ExternalPublishing || stats.Due == 0 {
		stats.Backlog = stats.Due
		return stats, nil
	}
	// Leave a full 50s attempt and 6s receipt write before the HTTP deadline.
	deadline, _ := ctx.Deadline()
	stop := deadline.Add(-time.Minute)
	after, id := "", int64(0)
	for time.Now().Before(stop) {
		jobs, err := s.duePage(ctx, scheduledFrom+" AND ("+nextTime+",id) > (?,?)", cutoff, after, id)
		if err != nil {
			return stats, err
		}
		if len(jobs) == 0 {
			break
		}
		for group := range slices.Chunk(jobs, 4) {
			if time.Now().After(stop) {
				break
			}
			s.runGroup(ctx, access, group, &stats)
		}
		last := jobs[len(jobs)-1]
		after, id = timeKey(*last.private.NextAt), last.ID
		if len(jobs) < 40 {
			break
		}
	}
	err := count(&stats.Backlog)
	return stats, err
}

func (s *Service) runDue(ctx context.Context, access checkCreator) error {
	now := time.Now()
	query := ` FROM official_publish_job WHERE active_draft_hash IS NOT NULL AND status IN ('pending','processing','submitting')
 AND ` + nextTime + " <= IF(status='submitting',?,?)"
	if s.ExternalPublishing {
		query += " AND NOT " + firstScheduled
	}
	jobs, err := s.duePage(ctx, query, timeKey(now.Add(-publishLease)), timeKey(now))
	if err != nil {
		return err
	}
	for group := range slices.Chunk(jobs, 4) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.runGroup(ctx, access, group, nil)
	}
	return nil
}

func (s *Service) duePage(ctx context.Context, query string, args ...any) ([]PublishJob, error) {
	rows, err := s.Jobs.db.QueryContext(ctx, "SELECT "+jobColumns+query+" ORDER BY "+nextTime+",id LIMIT 40", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // checked with Rows.Err
	var jobs []PublishJob
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// A versioned write to submitting, not the timer, grants the right to send.
func (s *Service) runGroup(ctx context.Context, access checkCreator, group []PublishJob, stats *PublishStats) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, j := range group {
		wg.Go(func() {
			run, done := context.WithTimeout(ctx, 50*time.Second)
			defer done()
			result, claimed, err := s.runOne(run, access, j)
			if !claimed && errors.Is(err, ErrPublishRace) {
				return
			}
			if err != nil {
				slog.Warn("发布任务核对失败", "job_id", j.ID, "status", j.Status)
			}
			if stats != nil {
				mu.Lock()
				defer mu.Unlock()
				if claimed {
					stats.Claimed++
				}
				// An early success receipt advances the cursor before the next batch.
				continuing := result.Status == "pending" && result.private.Cursor > j.private.Cursor
				if err != nil || (!continuing && result.Status != "processing" && result.Status != "succeeded") {
					stats.Failed++
				}
			}
		})
	}
	wg.Wait()
}

func (s *Service) runOne(ctx context.Context, access checkCreator, j PublishJob) (PublishJob, bool, error) {
	if j.Status == "submitting" {
		result, err := s.ageJob(ctx, j)
		return result, false, err
	}
	a, err := access(ctx, j.tenantID, j.private.UserID, j.appID, j.private.Binding)
	if err != nil {
		if j.Status == "pending" && errors.Is(err, provider.ErrForbidden) {
			j.pause(deliveryReason(err))
		} else {
			j.pollLater()
		}
		result, err := s.persist(ctx, j)
		return result, false, err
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
		return s.executePublication(ctx, scope, j)
	}
	// Claim the next poll window without ever resending a processing task.
	j.pollLater()
	j, err = s.persist(ctx, j)
	if err != nil {
		return j, false, err
	}
	result, err := s.RefreshPublishJob(ctx, scope, j.ID)
	return result, false, err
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
