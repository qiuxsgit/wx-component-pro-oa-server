package officialcontent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

var statsZone = time.FixedZone("UTC+8", 8*3600)

type AnalyticsReport struct {
	End      string                     `json:"end"`
	Days     map[string]*wxopen.Metrics `json:"days"`
	Articles []ArticleStats             `json:"articles"`
	Mass     []MassStats                `json:"mass"`
	Running  bool                       `json:"running"`
	Error    string                     `json:"error,omitempty"`
	Blocked  string                     `json:"blocked,omitempty"`
	Delayed  bool                       `json:"delayed"`
	Missing  bool                       `json:"missing"`
}
type ArticleStats struct {
	MsgID       string                `json:"msgid"`
	Date        string                `json:"date"`
	Title       string                `json:"title"`
	PublishType *int                  `json:"publish_type"`
	Total       wxopen.Metrics        `json:"total"`
	Trend       map[string]trendPoint `json:"trend,omitempty"`
}
type trendPoint struct {
	Read  *int `json:"read_user,omitempty"`
	Share *int `json:"share_user,omitempty"`
}
type MassStats struct {
	ID      string `json:"id"`
	Date    string `json:"date"`
	DataID  string `json:"msg_data_id"`
	Title   string `json:"title"`
	Target  string `json:"target"`
	Batches []struct {
		Index int `json:"index"`
		Counts
	} `json:"batches"`
}
type statsDay struct {
	Fans         []wxopen.AnalyticsRow `json:",omitempty"`
	FanDelay     bool                  `json:",omitempty"`
	ArticleDelay *bool                 `json:",omitempty"`
	Summary      *wxopen.Metrics
	SummaryDelay bool
	Articles     map[string]ArticleStats
	Trend        map[string]trendPoint
	Delayed      bool
}

func analyticsBlocked(a provider.Access) string {
	if !a.Verified {
		return "微信内容统计仅对已认证的公众号和服务号开放"
	}
	if !slices.Contains(a.FuncIDs, 7) {
		return "该账号未授予微信统计权限集 7，请重新授权"
	}
	return ""
}

const statsWhere = "tenant_id=? AND appid=? AND ownership_binding=?"

func (s *Service) statsCache(ctx context.Context, scope Scope, begin, end time.Time) (map[string]statsDay, bool, string, error) {
	rows, err := s.Jobs.db.QueryContext(ctx, `SELECT ref_date,payload,COALESCE(running_until>UTC_TIMESTAMP(),0),last_error FROM official_analytics_day WHERE `+statsWhere+` AND ref_date BETWEEN ? AND ? ORDER BY ref_date DESC`,
		scope.TenantID, scope.AppID, provider.Current(ctx).Binding, begin.Format(time.DateOnly), end.Format(time.DateOnly))
	if err != nil {
		return nil, false, "", err
	}
	defer rows.Close() //nolint:errcheck // rows.Err checks the completed read.
	days := make(map[string]statsDay)
	var running bool
	var message string
	for rows.Next() {
		var date time.Time
		var raw []byte
		var active bool
		var failure string
		var day statsDay
		if err = rows.Scan(&date, &raw, &active, &failure); err != nil {
			return nil, false, "", err
		}
		if err = json.Unmarshal(raw, &day); err != nil {
			return nil, false, "", err
		}
		if len(days) == 0 {
			running, message = active, failure
		}
		days[date.Format(time.DateOnly)] = day
	}
	return days, running, message, rows.Err()
}

func (s *Service) Analytics(ctx context.Context, scope Scope) (AnalyticsReport, error) {
	end := time.Now().In(statsZone).AddDate(0, 0, -1)
	r := AnalyticsReport{End: end.Format(time.DateOnly), Days: map[string]*wxopen.Metrics{}, Articles: []ArticleStats{}, Mass: []MassStats{}, Blocked: analyticsBlocked(provider.Current(ctx))}
	days, running, message, err := s.statsCache(ctx, scope, end.AddDate(0, 0, -59), end)
	if err != nil {
		return r, err
	}
	r.Running, r.Error = running, message
	articles := map[string]ArticleStats{}
	for i := range 60 {
		date := end.AddDate(0, 0, -i).Format(time.DateOnly)
		d := days[date]
		if d.Summary != nil {
			r.Days[date] = d.Summary
		}
		if i >= 30 {
			continue
		}
		r.Missing = r.Missing || d.Summary == nil || d.Trend == nil || d.Articles == nil
		r.Delayed = r.Delayed || d.Delayed || d.SummaryDelay || d.ArticleDelay != nil && *d.ArticleDelay
		for id, a := range d.Articles {
			if prior, ok := articles[id]; !ok || a.Total.Date >= prior.Total.Date {
				articles[id] = a
			}
		}
	}
	for id, a := range articles {
		a.Trend = map[string]trendPoint{}
		for date, d := range days {
			if date >= a.Date {
				if point, ok := d.Trend[id]; ok {
					a.Trend[date] = point
				}
			}
		}
		r.Articles = append(r.Articles, a)
	}
	slices.SortFunc(r.Articles, func(a, b ArticleStats) int { return strings.Compare(a.MsgID, b.MsgID) })
	err = s.massStats(ctx, scope, end, &r)
	return r, err
}

// Only expose the first title and per-batch counts. The task envelope also
// contains private recipient, operator and draft data.
func (s *Service) massStats(ctx context.Context, scope Scope, end time.Time, r *AnalyticsReport) error {
	begin := end.AddDate(0, 0, -29).Format(time.DateOnly)
	rows, err := s.Jobs.db.QueryContext(ctx, `SELECT id,payload->>'$.executed_at',COALESCE(payload->>'$.msg_data_id',''),
 COALESCE(payload->>'$.articles[0].title',''),COALESCE(payload->>'$.audience_label',''),payload->'$.batches'
 FROM official_publish_job WHERE tenant_id=? AND appid=? AND payload->>'$._task.Binding'=? AND status IN ('succeeded','partial')
 AND payload->>'$.mode'='mass' AND payload->>'$.executed_at'>=? ORDER BY id DESC`,
		scope.TenantID, scope.AppID, provider.Current(ctx).Binding, end.AddDate(0, 0, -30).Format(time.DateOnly))
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // rows.Err checks the completed read.
	for rows.Next() {
		var item MassStats
		var date string
		var batches []byte
		if err = rows.Scan(&item.ID, &date, &item.DataID, &item.Title, &item.Target, &batches); err != nil {
			return err
		}
		at, err := time.Parse(time.RFC3339, date)
		if err != nil {
			return err
		}
		item.Date = at.In(statsZone).Format(time.DateOnly)
		if item.Date < begin || item.Date > r.End {
			continue
		}
		if err = json.Unmarshal(batches, &item.Batches); err != nil {
			return err
		}
		r.Mass = append(r.Mass, item)
	}
	return rows.Err()
}
