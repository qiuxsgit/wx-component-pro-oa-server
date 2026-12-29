package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

// SyncAnalytics runs from the daily scheduler. A manual first refresh can
// require 92 calls, so return after claiming the day and let the UI poll.
func (s *Service) SyncAnalytics(ctx context.Context, scope Scope) error {
	return s.startAnalytics(ctx, scope, false)
}
func (s *Service) RefreshAnalytics(ctx context.Context, scope Scope) error {
	return s.startAnalytics(ctx, scope, true)
}

func (s *Service) startAnalytics(ctx context.Context, scope Scope, async bool) error {
	a := provider.Current(ctx)
	if msg := analyticsBlocked(a); msg != "" {
		return InputError(msg)
	}
	end := time.Now().In(statsZone).AddDate(0, 0, -1)
	release, err := s.claimAnalytics(ctx, scope, end)
	if err != nil {
		return err
	}
	run := func(ctx context.Context) error {
		work, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		err := s.pullAnalytics(work, scope, end)
		msg := ""
		if err != nil {
			msg = "部分微信统计同步失败，请稍后重试"
			var wxErr *wxopen.APIError
			if errors.As(err, &wxErr) {
				msg = fmt.Sprintf("微信统计同步失败（%d），请核对账号授权和接口额度后重试", wxErr.ErrCode)
			}
		}
		return errors.Join(err, release(&msg))
	}
	if async {
		go func() { _ = run(context.WithoutCancel(ctx)) }()
		return nil
	}
	return run(ctx)
}

// All writers share yesterday's lease, even when updating earlier dates.
// A partial export must leave the OA report's last refresh error intact.
func (s *Service) claimAnalytics(ctx context.Context, scope Scope, end time.Time) (func(*string) error, error) {
	args := []any{scope.TenantID, scope.AppID, provider.Current(ctx).Binding, end.Format(time.DateOnly)}
	id, err := s.Jobs.ids.Next(ctx, "official_analytics_day")
	if err != nil {
		return nil, err
	}
	_, err = s.Jobs.db.ExecContext(ctx, `INSERT INTO official_analytics_day(tenant_id,appid,ownership_binding,ref_date,id,payload)
 VALUES(?,?,?,?,?,'{}') ON DUPLICATE KEY UPDATE id=id`, append(args, id)...)
	if err != nil {
		return nil, err
	}
	res, err := s.Jobs.db.ExecContext(ctx, `UPDATE official_analytics_day SET running_until=UTC_TIMESTAMP()+INTERVAL 6 MINUTE
 WHERE `+statsWhere+` AND ref_date=? AND (running_until IS NULL OR running_until<=UTC_TIMESTAMP())`, args...)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, InputError("该公众号统计正在同步，请稍后查看")
	}
	return func(message *string) error {
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		_, err := s.Jobs.db.ExecContext(cleanup, "UPDATE official_analytics_day SET running_until=NULL,last_error=COALESCE(?,last_error) WHERE "+statsWhere+" AND ref_date=?", append([]any{message}, args...)...)
		return err
	}, nil
}

func (s *Service) pullAnalytics(ctx context.Context, scope Scope, end time.Time) error {
	days, _, _, err := s.statsCache(ctx, scope, end.AddDate(0, 0, -59), end)
	if err != nil {
		return err
	}
	token, err := s.token(ctx, scope.AppID, true)
	if err != nil {
		return err
	}
	fetch := func(method, begin, last string) (wxopen.AnalyticsResult, error) {
		return retryOfficial(ctx, s, scope.AppID, true, token, func(t string) (wxopen.AnalyticsResult, error) {
			token = t
			return s.Wx.Analytics(ctx, t, method, begin, last)
		})
	}
	// The preceding 30 days are required for comparison only.
	var firstErr error
	for offset := 0; offset < 60; offset += 30 {
		last := end.AddDate(0, 0, -offset)
		summary, err := fetch("getbizsummary", last.AddDate(0, 0, -29).Format(time.DateOnly), last.Format(time.DateOnly))
		if err != nil {
			return err
		}
		summaries := map[string]*wxopen.Metrics{}
		for _, row := range summary.List {
			summaries[row.Date] = row.Detail
		}
		for i := range 30 {
			date := last.AddDate(0, 0, -i).Format(time.DateOnly)
			day := days[date]
			day.mergeSummary(summaries[date], summary.Delayed())
			// Re-fetch the latest cumulative snapshot for every publication day.
			// Daily read/share history is immutable unless delayed or still missing.
			if offset == 0 {
				if err = day.pullArticles(date, end.Format(time.DateOnly), fetch); err != nil {
					day.Delayed = true
					if firstErr == nil {
						firstErr = err
					}
					var apiErr *wxopen.APIError
					if errors.As(err, &apiErr) && (apiErr.ErrCode == 45009 || apiErr.ErrCode == 48001 || wxopen.IsTokenInvalid(err)) {
						return err
					}
				}
			}
			if err = s.saveStatsDay(ctx, scope, date, day); err != nil {
				return err
			}
		}
	}
	return firstErr
}

func (s *Service) saveStatsDay(ctx context.Context, scope Scope, date string, day statsDay) error {
	data, err := json.Marshal(day)
	if err != nil {
		return err
	}
	id, err := s.Jobs.ids.Next(ctx, "official_analytics_day")
	if err != nil {
		return err
	}
	_, err = s.Jobs.db.ExecContext(ctx, `INSERT INTO official_analytics_day(id,tenant_id,appid,ownership_binding,ref_date,payload)
    VALUES(?,?,?,?,?,?) ON DUPLICATE KEY UPDATE payload=?`, id, scope.TenantID, scope.AppID, provider.Current(ctx).Binding, date, data, data)
	return err
}

func (d *statsDay) pullArticles(date, last string, fetch func(string, string, string) (wxopen.AnalyticsResult, error)) error {
	delayed := false
	if d.Articles == nil || len(d.Articles) > 0 || d.Delayed || d.ArticleDelay != nil && *d.ArticleDelay || date == last || d.Summary != nil && d.Summary.Posts != nil && *d.Summary.Posts > 0 {
		result, err := fetch("getarticletotaldetail", date, date)
		if err != nil {
			return err
		}
		delayed = result.Delayed()
		d.mergeArticleTotals(date, last, result.List, delayed)
	}
	if d.Trend == nil || d.Delayed || date == last {
		trend := map[string]trendPoint{}
		for _, method := range []string{"getarticleread", "getarticleshare"} {
			result, err := fetch(method, date, date)
			if err != nil {
				return err
			}
			delayed = delayed || result.Delayed()
			for _, row := range result.List {
				if row.Date != date || row.Detail == nil || row.MsgID == "" {
					continue
				}
				point := trend[row.MsgID]
				if method == "getarticleread" {
					point.Read = row.Detail.Read
				} else {
					point.Share = row.Detail.Share
				}
				trend[row.MsgID] = point
			}
		}
		if delayed {
			for id, prior := range d.Trend {
				point := trend[id]
				if point.Read == nil {
					point.Read = prior.Read
				}
				if point.Share == nil {
					point.Share = prior.Share
				}
				trend[id] = point
			}
		}
		d.Trend = trend
	}
	d.Delayed = delayed
	return nil
}

func (d *statsDay) mergeSummary(detail *wxopen.Metrics, delayed bool) {
	present := detail != nil && (detail.Read != nil || detail.Share != nil || len(detail.Sources) > 0 || detail.Collect != nil || detail.Comments != nil || detail.Posts != nil)
	d.SummaryDelay = delayed || !present && d.Summary != nil
	if !delayed && present {
		d.Summary = detail
	}
}

func (a ArticleStats) hasTotal() bool {
	return a.Total.Date != "" && (a.Total.Read != nil || a.Total.Share != nil || a.Total.Finish != nil)
}

func (d *statsDay) mergeArticleTotals(date, last string, rows []wxopen.AnalyticsRow, delayed bool) {
	d.ArticleDelay = &delayed
	if delayed {
		return
	}
	first, _ := time.Parse(time.DateOnly, date)
	last = min(last, first.AddDate(0, 0, 29).Format(time.DateOnly))
	// Validate the complete publication day before replacing its last good ranking.
	fresh := make(map[string]ArticleStats, len(rows))
	for _, row := range rows {
		if row.Date != date || row.MsgID == "" {
			continue
		}
		a, exists := fresh[row.MsgID]
		if !exists {
			a = ArticleStats{MsgID: row.MsgID, Date: date, Title: row.Title, PublishType: row.PublishType}
			if a.Title == "" {
				a.Title = d.Articles[row.MsgID].Title
			}
			if a.PublishType == nil {
				a.PublishType = d.Articles[row.MsgID].PublishType
			}
		}
		for _, total := range row.Totals {
			if total.Date >= date && total.Date <= last && total.Date >= a.Total.Date {
				a.Total = total
			}
		}
		fresh[row.MsgID] = a
	}
	for id, prior := range d.Articles {
		if current, ok := fresh[id]; !ok || current.Total.Date < prior.Total.Date {
			delayed = true
			return
		}
	}
	for _, a := range fresh {
		if !a.hasTotal() {
			delayed = true
			return
		}
	}
	d.Articles = fresh
}
