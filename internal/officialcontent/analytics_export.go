package officialcontent

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

type AnalyticsDay struct {
	Code   int                        `json:"wx_code,omitempty"`
	Date   string                     `json:"date"`
	Kind   string                     `json:"kind"`
	State  string                     `json:"state"`
	Values map[string]float64         `json:"values,omitempty"`
	Groups map[string][]analyticsItem `json:"groups,omitempty"`
}

type analyticsItem struct {
	ID     string             `json:"id"`
	Name   string             `json:"name"`
	Values map[string]float64 `json:"values"`
	Labels map[string]string  `json:"labels,omitempty"`
}

func (s *Service) ExportAnalytics(ctx context.Context, scope Scope, begin, end time.Time, refresh bool) (out []AnalyticsDay, err error) {
	a := provider.Current(ctx)
	content := analyticsBlocked(a) == ""
	fans := a.Verified && slices.Contains(a.FuncIDs, 2)
	yesterday := time.Now().In(statsZone).AddDate(0, 0, -1)
	refresh = refresh && (content || fans)
	if refresh {
		release, claimErr := s.claimAnalytics(ctx, scope, yesterday)
		if claimErr != nil {
			return nil, claimErr
		}
		defer func() { err = errors.Join(err, release(nil)) }()
	}
	var days map[string]statsDay
	if content || fans {
		days, _, _, err = s.statsCache(ctx, scope, begin, end)
		if err != nil {
			return nil, err
		}
	}
	var results map[string]exportResult
	if refresh {
		results, err = s.fetchExport(ctx, scope, begin, end, content, fans)
		if err != nil {
			return nil, err
		}
		current, err := a.Client.AccountAccess(ctx, scope.TenantID, scope.AppID, a.Binding)
		if err != nil {
			return nil, err
		}
		content = content && analyticsBlocked(current) == ""
		fans = fans && current.Verified && slices.Contains(current.FuncIDs, 2)
	}
	for day := begin; !day.After(end); day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		d := days[date]
		changed := false
		for _, kind := range []string{"oa", "fans", "articles"} {
			row := AnalyticsDay{Date: date, Kind: kind, State: "blocked"}
			if kind == "fans" && fans || kind != "fans" && content {
				result := results[kind+date]
				row.State, row.Code = result.state, result.code
				if refresh && (row.State == "" || row.State == "delayed") {
					d.applyExport(kind, date, yesterday.Format(time.DateOnly), result)
					changed = true
				}
				if row.State == "" {
					d.export(&row)
				}
			}
			out = append(out, row)
		}
		if changed {
			if err = s.saveStatsDay(ctx, scope, date, d); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

type exportResult struct {
	code  int
	rows  []wxopen.AnalyticsRow
	state string
}

func (d *statsDay) applyExport(kind, date, last string, result exportResult) {
	delayed := result.state == "delayed"
	rows := result.rows
	switch kind {
	case "fans":
		d.FanDelay = delayed || len(rows) == 0 && len(d.Fans) > 0
		if !delayed && len(rows) > 0 {
			d.Fans = rows
		}
	case "oa":
		var detail *wxopen.Metrics
		if len(rows) > 0 {
			detail = rows[0].Detail
		}
		d.mergeSummary(detail, delayed)
	case "articles":
		d.mergeArticleTotals(date, last, rows, delayed)
	}
}

func (s *Service) fetchExport(ctx context.Context, scope Scope, begin, end time.Time, content, fans bool) (map[string]exportResult, error) {
	results := map[string]exportResult{}
	// Both scopes were checked independently. The publishing token helper
	// requires scope 7, so it cannot be used for a fans-only authorization.
	token, err := s.Tokens.Token(ctx, scope.AppID)
	if err != nil {
		return nil, err
	}
	var refreshErr error
	for _, part := range []struct {
		kind, method string
		span         int
		allowed      bool
	}{
		{"fans", "getusersummary", 7, fans},
		{"oa", "getbizsummary", 30, content},
		{"articles", "getarticletotaldetail", 1, content},
	} {
		if !part.allowed {
			continue
		}
		state := ""
		code := 0
		for start := begin; !start.After(end); start = start.AddDate(0, 0, part.span) {
			last := start.AddDate(0, 0, part.span-1)
			if last.After(end) {
				last = end
			}
			var result wxopen.AnalyticsResult
			if refreshErr != nil {
				code = 0
				state = "error"
			} else if state != "limited" {
				fetch := func() (wxopen.AnalyticsResult, error) {
					return s.Wx.Analytics(ctx, token, part.method, start.Format(time.DateOnly), last.Format(time.DateOnly))
				}
				result, err = fetch()
				if wxopen.IsTokenInvalid(err) {
					refreshErr = s.Tokens.Invalidate(ctx, scope.AppID)
					if refreshErr == nil {
						token, refreshErr = s.Tokens.Token(ctx, scope.AppID)
					}
					if refreshErr == nil {
						result, err = fetch()
					}
				}
				state = exportState(result, err)
				code = 0
				var api *wxopen.APIError
				if errors.As(err, &api) {
					code = api.ErrCode
				}
			}
			byDate := map[string][]wxopen.AnalyticsRow{}
			for _, row := range result.List {
				byDate[row.Date] = append(byDate[row.Date], row)
			}
			for t := start; !t.After(last); t = t.AddDate(0, 0, 1) {
				date := t.Format(time.DateOnly)
				row := exportResult{rows: byDate[date], state: state, code: code}
				if state == "limited" {
					row.state = "error"
				}
				results[part.kind+date] = row
			}
		}
	}
	return results, nil
}

func exportState(result wxopen.AnalyticsResult, err error) string {
	var api *wxopen.APIError
	if errors.As(err, &api) {
		switch api.ErrCode {
		case 61503:
			return "delayed"
		case 45009:
			return "limited"
		case 48001, 48004, 50001, 61003, 61007:
			return "blocked"
		}
	}
	if err != nil {
		return "error"
	}
	if result.Delayed() {
		return "delayed"
	}
	return ""
}

func (d statsDay) export(row *AnalyticsDay) {
	row.State = "empty"
	switch row.Kind {
	case "oa":
		if d.SummaryDelay {
			row.State = "delayed"
			return
		}
		if d.Summary == nil {
			return
		}
		row.Values = map[string]float64{}
		addMeasurement(row.Values, "oa_read_daily_avg", d.Summary.Read)
		addMeasurement(row.Values, "oa_share_daily_avg", d.Summary.Share)
		for _, source := range d.Summary.Sources {
			name := strings.TrimSpace(source.Name)
			if name == "" || name == "全部" || source.Count == nil {
				continue
			}
			row.source("sources", name, name, *source.Count)
		}
	case "fans":
		if d.FanDelay {
			row.State = "delayed"
			return
		}
		row.Values = map[string]float64{}
		var missingNew, missingCancel bool
		for _, source := range d.Fans {
			missingNew = missingNew || source.NewUser == nil
			missingCancel = missingCancel || source.CancelUser == nil
			addMeasurement(row.Values, "oa_new_user", source.NewUser)
			addMeasurement(row.Values, "oa_cancel_user", source.CancelUser)
			if source.UserSource == nil || source.NewUser == nil {
				continue
			}
			id := strconv.Itoa(*source.UserSource)
			name := followSourceNames[*source.UserSource]
			if name == "" {
				name = "渠道 " + id
			}
			row.source("follow_sources", id, name, *source.NewUser)
		}
		if missingNew {
			delete(row.Values, "oa_new_user")
		}
		if missingCancel {
			delete(row.Values, "oa_cancel_user")
		}
	case "articles":
		if d.ArticleDelay == nil && d.Delayed || d.ArticleDelay != nil && *d.ArticleDelay {
			row.State = "delayed"
			return
		}
		if d.Articles == nil {
			return
		}
		items := make([]analyticsItem, 0, len(d.Articles))
		for _, a := range d.Articles {
			if a.Date != row.Date || !a.hasTotal() {
				row.State = "delayed"
				return
			}
			values := map[string]float64{}
			addMeasurement(values, "read", a.Total.Read)
			addMeasurement(values, "share", a.Total.Share)
			if a.Total.Finish != nil {
				values["finish"] = *a.Total.Finish
			}
			items = append(items, analyticsItem{ID: a.MsgID, Name: a.Title, Values: values, Labels: map[string]string{"date": a.Date, "stat_date": a.Total.Date}})
		}
		slices.SortFunc(items, func(a, b analyticsItem) int {
			if n := cmp.Compare(b.Values["read"], a.Values["read"]); n != 0 {
				return n
			}
			return strings.Compare(a.ID, b.ID)
		})
		row.Groups = map[string][]analyticsItem{"articles": items}
	}
	if len(row.Values)+len(row.Groups) > 0 {
		row.State = "ok"
	}
}

var followSourceNames = map[int]string{0: "其他合计", 1: "公众号搜索", 17: "名片分享", 30: "扫描二维码", 57: "文章内账号名称", 100: "微信广告", 161: "他人转载", 149: "小程序关注", 200: "视频号", 201: "直播"}

func addMeasurement(values map[string]float64, key string, n *int) {
	if n != nil {
		values[key] += float64(*n)
	}
}

func (d *AnalyticsDay) source(group, id, name string, count int) {
	if d.Groups == nil {
		d.Groups = map[string][]analyticsItem{}
	}
	d.Groups[group] = append(d.Groups[group], analyticsItem{ID: id, Name: name, Values: map[string]float64{"count": float64(count)}})
}
