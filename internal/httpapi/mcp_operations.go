package httpapi

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func readMCPOperation(ctx context.Context, s *oa.Service, menus *officialmenu.Service, replies officialreply.Handler, scope oa.Scope, name string, raw json.RawMessage) (any, error) {
	a := provider.Current(ctx)
	if a.UserID <= 0 || a.Binding == "" || a.AppID != scope.AppID || a.TenantID != scope.TenantID {
		return nil, provider.ErrForbidden
	}
	var in struct {
		AppID     string `json:"appid"`
		Kind      string `json:"kind"`
		Value     string `json:"value"`
		MediaID   string `json:"media_id"`
		ArticleID string `json:"article_id"`
		JobID     string `json:"job_id"`
		MsgID     string `json:"msgid"`
		Offset    int    `json:"offset"`
		Limit     int    `json:"limit"`
	}
	in.Limit = 20
	if len(raw) > 0 && json.Unmarshal(raw, &in) != nil || in.Offset < 0 || in.Limit < 1 || in.Limit > 50 {
		return nil, oa.InputError("查询参数无效")
	}
	if in.AppID != "" && in.AppID != scope.AppID {
		return nil, provider.ErrForbidden
	}
	switch name {
	case "get_oa_capabilities":
		caps, err := s.Capabilities(ctx, scope.AppID)
		if err != nil {
			return nil, err
		}
		if caps.Publish.Available && (!a.Verified || !slices.Contains(a.FuncIDs, 7)) {
			caps.Publish = oa.Capability{Reason: "permission"}
			if !a.Verified {
				caps.Publish.Reason = "unverified"
			}
		}
		return map[string]any{"material": caps.Material, "draft": caps.Draft, "publish": caps.Publish, "mass": caps.Publish, "verified": a.Verified, "service_account": a.ServiceAccount}, nil
	case "list_materials", "list_published_articles":
		var page wxopen.OfficialPage
		var err error
		if name == "list_materials" {
			page, err = s.ListMaterials(ctx, scope.AppID, in.Kind, in.Offset, min(in.Limit, 20))
		} else {
			page, err = s.ListPublished(ctx, scope.AppID, in.Offset, min(in.Limit, 20))
		}
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(page.Items))
		for _, item := range page.Items {
			items = append(items, map[string]any{"media_id": item.MediaID, "article_id": item.ArticleID, "name": item.Name, "update_time": item.Update, "articles": mcpNews(item.Content.Articles, false)})
		}
		return map[string]any{"items": items, "total": page.Total}, nil
	case "get_material":
		item, err := s.GetMaterial(ctx, scope.AppID, "news", in.MediaID)
		if err != nil {
			return nil, err
		}
		if len(item.Articles) == 0 {
			return nil, oa.InputError("仅支持查看图文素材")
		}
		return map[string]any{"media_id": in.MediaID, "articles": mcpNews(item.Articles, true)}, nil
	case "get_published_article":
		group, err := s.GetPublished(ctx, scope.AppID, in.ArticleID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"article_id": in.ArticleID, "articles": mcpNews(group.Articles, true)}, nil
	case "list_publish_jobs":
		jobs, total, err := s.ListPublishJobs(ctx, scope, in.Offset, in.Limit)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(jobs))
		for _, job := range jobs {
			items = append(items, mcpJob(job))
		}
		return map[string]any{"items": items, "total": total}, nil
	case "get_publish_job":
		id, err := strconv.ParseInt(in.JobID, 10, 64)
		if err != nil || id <= 0 {
			return nil, oa.InputError("请提供有效的发布任务编号")
		}
		job, err := s.ReadPublishJob(ctx, scope, id)
		if err != nil {
			return nil, err
		}
		return mcpJob(job), nil
	case "get_analytics_report", "get_article_analytics", "get_mass_analytics":
		if !slices.Contains(a.Permissions, "oa.analytics.view") || !a.Verified || !slices.Contains(a.FuncIDs, 7) {
			return nil, provider.ErrForbidden
		}
		report, err := s.Analytics(ctx, scope)
		if err != nil {
			return nil, err
		}
		return mcpAnalytics(report, name, in.MsgID)
	case "get_live_menu", "get_menu_drafts", "compare_menu":
		q := officialmenu.Scope{TenantID: scope.TenantID, AppID: scope.AppID}
		if name == "get_live_menu" {
			return menus.Live(ctx, q)
		}
		state, err := menus.Drafts(ctx, q)
		if err != nil {
			return nil, err
		}
		for i := range state.Drafts {
			state.Drafts[i].UpdatedBy = ""
		}
		if state.Pending != nil && state.Pending.Draft != nil {
			state.Pending.Draft.UpdatedBy = ""
		}
		if name == "get_menu_drafts" {
			return state, nil
		}
		live, err := menus.Live(ctx, q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"live": live, "drafts": state.Drafts, "pending": state.Pending}, nil
	case "get_auto_reply", "test_auto_reply":
		cfg, err := replies.Load(ctx, scope.TenantID, scope.AppID, a.Binding)
		if err != nil {
			return nil, err
		}
		if name == "get_auto_reply" {
			return cfg, nil
		}
		if in.Kind == "" {
			return nil, oa.InputError("请选择测试消息类型")
		}
		i := cfg.Match(in.Kind, in.Value)
		out := map[string]any{"version": cfg.Version, "enabled": cfg.Enabled, "index": i}
		if i >= 0 {
			out["rule"] = cfg.Rules[i]
		}
		return out, nil
	default:
		return nil, provider.ErrForbidden
	}
}

// WeChat article maps can contain fields outside the published content contract.
func mcpNews(articles []wxopen.OfficialArticle, detail bool) []wxopen.OfficialArticle {
	items := make([]wxopen.OfficialArticle, 0, len(articles))
	for _, article := range articles {
		item := wxopen.OfficialArticle{}
		for _, key := range []string{"title", "author", "digest", "article_type", "article_url", "url", "content_source_url", "thumb_media_id", "is_deleted", "idx", "content"} {
			if value, ok := article[key]; ok && (key != "content" || detail) {
				item[key] = value
			}
		}
		items = append(items, item)
	}
	return items
}

// Never expose the task envelope, operator, audience, message payload or raw upstream response.
func mcpJob(job oa.PublishJob) map[string]any {
	latest := job.SubmittedAt
	if job.ExecutedAt != nil && job.ExecutedAt.After(latest) {
		latest = *job.ExecutedAt
	}
	if job.ResultConfirmedAt != nil && job.ResultConfirmedAt.After(latest) {
		latest = *job.ResultConfirmedAt
	}
	if job.ResolvedAt != nil && job.ResolvedAt.After(latest) {
		latest = *job.ResolvedAt
	}
	return map[string]any{
		"version": job.Version, "scheduled_at": job.ScheduledAt, "job_id": strconv.FormatInt(job.ID, 10), "mode": job.Mode, "status": job.Status, "wechat_status": job.WechatStatus,
		"article_id": job.ArticleID, "failure_reason": job.FailureReason, "fail_idx": job.Failed, "submit_code": job.SubmitCode,
		"submitted_at": job.SubmittedAt, "executed_at": job.ExecutedAt, "result_confirmed_at": job.ResultConfirmedAt,
		"resolved_at": job.ResolvedAt, "last_event_at": latest,
	}
}

func mcpAnalytics(report oa.AnalyticsReport, name, msgID string) (any, error) {
	out := map[string]any{"end": report.End, "missing": report.Missing, "delayed": report.Delayed, "running": report.Running, "blocked": report.Blocked, "error": report.Error}
	switch name {
	case "get_article_analytics":
		i := slices.IndexFunc(report.Articles, func(a oa.ArticleStats) bool { return a.MsgID == msgID })
		if i < 0 {
			return nil, oa.ErrNotFound
		}
		out["article"] = report.Articles[i]
	case "get_mass_analytics":
		for i := range report.Mass {
			report.Mass[i].Target = ""
		}
		out["mass"] = report.Mass
	default:
		out["days"] = report.Days
		out["articles"] = report.Articles
	}
	return out, nil
}
