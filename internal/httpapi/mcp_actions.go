package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/filestorage"
	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

// Approval comes only from the signed envelope. Each operation also requires a
// live token grant (mcp-access) and the member's current account permission.
var mcpActions = map[string]struct {
	permission string
	approval   bool
}{
	"prepare_draft_asset":    {"oa.content.manage", false},
	"confirm_draft_asset":    {"oa.content.manage", false},
	"set_draft_cover":        {"oa.content.manage", false},
	"insert_article_image":   {"oa.content.manage", false},
	"quote_image_generation": {"oa.content.manage", false},
	"create_image_job":       {"oa.content.manage", true},
	"get_image_job":          {"oa.content.manage", false},
	"get_fan_summary":        {"oa.fans.view", false},
	"list_fan_tags":          {"oa.fans.view", false},
	"get_fan_sync_status":    {"oa.fans.view", false},
	"save_menu_draft":        {"oa.menu.manage", false},
	"update_auto_reply":      {"oa.reply.manage", true},
	"publish_menu":           {"oa.menu.publish", true},
	"publish_article":        {"oa.publish", true},
	"mass_send":              {"oa.mass.send", true},
	"estimate_mass_audience": {"oa.mass.send", false},
	"manage_publish_job":     {"oa.publish", true},
	"manage_mass_job":        {"oa.mass.send", true},
}

func mcpAction(ctx context.Context, s *oa.Service, menus *officialmenu.Service, replies officialreply.Handler, scope oa.Scope, name string, approved bool, raw json.RawMessage) (any, error) {
	rule, ok := mcpActions[name]
	if !ok {
		return readMCPOperation(ctx, s, menus, replies, scope, name, raw)
	}
	a := provider.Current(ctx)
	if rule.approval && !approved || !slices.Contains(a.Permissions, rule.permission) {
		return nil, provider.ErrForbidden
	}
	decode := json.NewDecoder(bytes.NewReader(raw))
	decode.DisallowUnknownFields()
	const invalid = oa.InputError("请核对公众号操作参数")
	switch name {
	case "prepare_draft_asset":
		var in struct {
			AppID string `json:"appid"`
			filestorage.Request
		}
		if decode.Decode(&in) != nil {
			return nil, invalid
		}
		return s.PrepareDraftAsset(ctx, scope, in.Request)
	case "confirm_draft_asset":
		var in struct {
			AppID string `json:"appid"`
			filestorage.Receipt
		}
		if decode.Decode(&in) != nil {
			return nil, invalid
		}
		asset, err := s.ConfirmDraftAsset(ctx, scope, in.Receipt)
		if err != nil {
			return nil, err
		}
		return gin.H{"asset_id": strconv.FormatInt(asset.ID, 10), "content_type": asset.ContentType, "size": asset.Size}, nil
	case "set_draft_cover", "insert_article_image":
		var in struct {
			AppID           string `json:"appid"`
			DraftID         int64  `json:"draft_id,string"`
			ArticleID       string `json:"article_id"`
			ArticleRevision string `json:"article_revision"`
			AssetID         string `json:"asset_id"`
			After           string `json:"after_quote"`
		}
		if decode.Decode(&in) != nil || in.DraftID <= 0 || in.ArticleID == "" || in.ArticleRevision == "" || in.AssetID == "" {
			return nil, invalid
		}
		args := draftArgs{DraftID: in.DraftID, ArticleID: in.ArticleID, ArticleRevision: in.ArticleRevision, Article: oa.PlatformArticleInput{}}
		if name == "set_draft_cover" {
			args.Article["cover_asset_id"], _ = json.Marshal(in.AssetID)
		} else {
			article, err := args.currentArticle(ctx, s, scope)
			if err != nil {
				return nil, err
			}
			body, err := oa.InsertArticleImage(article.Content, in.After, in.AssetID)
			if err != nil {
				return nil, err
			}
			args.Article["content"], _ = json.Marshal(body)
		}
		return args.write(ctx, s, scope, "update_platform_article")
	case "quote_image_generation", "create_image_job":
		var in struct {
			AppID string `json:"appid"`
			oa.ImageJobInput
		}
		if decode.Decode(&in) != nil {
			return nil, invalid
		}
		jobs := oa.NewImageJobs(s, a.Client)
		if name == "quote_image_generation" {
			return jobs.Quote(ctx, scope, a.UserID, in.ImageJobInput)
		}
		return jobs.Start(ctx, scope, a.UserID, in.ImageJobInput)
	case "get_image_job":
		var in struct {
			AppID string `json:"appid"`
			JobID int64  `json:"job_id,string"`
		}
		if decode.Decode(&in) != nil || in.JobID <= 0 {
			return nil, invalid
		}
		return oa.NewImageJobs(s, a.Client).Get(ctx, scope, in.JobID)
	case "get_fan_summary":
		return s.FanSummary(ctx, scope)
	case "list_fan_tags":
		tags, err := s.FanTags(ctx, scope, false)
		return gin.H{"items": tags}, err
	case "get_fan_sync_status":
		logs, err := s.FanLogs(ctx, scope)
		if err != nil {
			return nil, err
		}
		if len(logs) == 0 {
			return gin.H{"status": "none"}, nil
		}
		return gin.H{"status": logs[0].Kind, "happened": logs[0].Happened}, nil
	case "update_auto_reply":
		var in struct {
			AppID  string `json:"appid"`
			Config struct {
				Version *int                 `json:"version"`
				Enabled *bool                `json:"enabled"`
				Rules   []officialreply.Rule `json:"rules"`
			} `json:"config"`
		}
		if decode.Decode(&in) != nil || in.Config.Version == nil || *in.Config.Version < 0 || in.Config.Enabled == nil {
			return nil, invalid
		}
		cfg := officialreply.Config{Version: *in.Config.Version, Enabled: *in.Config.Enabled, Rules: in.Config.Rules}
		if err := cfg.Validate(); err != nil {
			return nil, oa.InputError(err.Error())
		}
		if err := scope.Recheck(ctx); err != nil {
			return nil, err
		}
		return replies.Save(ctx, scope.TenantID, scope.AppID, a.Binding, cfg)
	case "save_menu_draft", "publish_menu":
		q := officialmenu.Scope{TenantID: scope.TenantID, AppID: scope.AppID, Actor: a.Actor, Recheck: scope.Recheck}
		if name == "save_menu_draft" {
			var in struct {
				AppID string             `json:"appid"`
				Draft officialmenu.Draft `json:"draft"`
			}
			if decode.Decode(&in) != nil || in.Draft.Button == nil {
				return nil, invalid
			}
			state, err := menus.Save(ctx, q, in.Draft)
			if err != nil {
				return nil, err
			}
			idx := len(state.Drafts) - 1
			if in.Draft.ID != 0 {
				idx = slices.IndexFunc(state.Drafts, func(d officialmenu.Draft) bool { return d.ID == in.Draft.ID })
			}
			d := state.Drafts[idx]
			return gin.H{"draft_id": strconv.FormatInt(d.ID, 10), "version": d.Version, "name": d.Name}, nil
		}
		var in struct {
			AppID    string `json:"appid"`
			DraftID  int64  `json:"draft_id,string"`
			Version  int64  `json:"version"`
			Revision string `json:"revision"`
			Action   string `json:"action"`
		}
		if decode.Decode(&in) != nil || in.DraftID <= 0 || in.Version <= 0 || in.Revision == "" || (in.Action != "" && in.Action != "create") {
			return nil, invalid
		}
		_, err := menus.Publish(ctx, q, officialmenu.Operation{ID: in.DraftID, Version: in.Version, Revision: in.Revision, Action: in.Action})
		if err != nil {
			return nil, err
		}
		return gin.H{"draft_id": strconv.FormatInt(in.DraftID, 10), "version": in.Version, "published": true}, nil
	case "estimate_mass_audience":
		var in struct {
			AppID    string      `json:"appid"`
			Audience oa.Audience `json:"audience"`
		}
		if decode.Decode(&in) != nil {
			return nil, invalid
		}
		count, batches, err := s.AudienceEstimate(ctx, scope, in.Audience)
		return gin.H{"count": count, "batches": batches}, err
	case "publish_article", "mass_send":
		var in struct {
			AppID string `json:"appid"`
			oa.PublishInput
		}
		if decode.Decode(&in) != nil || in.Mode != "" || in.MediaID == "" || in.Revision == "" {
			return nil, invalid
		}
		in.Mode = "publish"
		if name == "mass_send" {
			in.Mode = "mass"
			if in.Audience.Kind == "" {
				return nil, invalid
			}
			if err := oa.ValidateAudienceAccess(ctx, in.Audience); err != nil {
				return nil, err
			}
			if in.Audience.Kind == "filter" || in.Audience.Kind == "openids" {
				scope = withMCPFanCheck(scope, a)
			}
		} else if in.Audience.Kind != "" || in.AllowReprint {
			return nil, invalid
		}
		job, err := s.StartPublication(ctx, scope, in.PublishInput)
		if err != nil {
			return nil, err
		}
		return mcpJob(job), nil
	case "manage_publish_job", "manage_mass_job":
		var in struct {
			AppID       string     `json:"appid"`
			JobID       int64      `json:"job_id,string"`
			Action      string     `json:"action"`
			Version     *int       `json:"version"`
			ScheduledAt *time.Time `json:"scheduled_at"`
		}
		if decode.Decode(&in) != nil || in.JobID <= 0 || in.Version == nil || *in.Version < 0 || in.Action == "" {
			return nil, invalid
		}
		job, err := s.ReadPublishJob(ctx, scope, in.JobID)
		if err != nil {
			return nil, err
		}
		if !mcpJobMatches(name, job.Mode) {
			return nil, provider.ErrForbidden
		}
		if job.RequiresFanAccess() {
			scope = withMCPFanCheck(scope, a)
			if err := scope.Recheck(ctx); err != nil {
				return nil, err
			}
		}
		job, err = s.ControlPublication(ctx, scope, in.JobID, oa.JobControl{Action: in.Action, Version: *in.Version, ScheduledAt: in.ScheduledAt})
		if err != nil {
			return nil, err
		}
		return mcpJob(job), nil
	}
	return nil, provider.ErrForbidden
}

func mcpJobMatches(tool, mode string) bool {
	return tool == "manage_mass_job" && mode == "mass" || tool == "manage_publish_job" && (mode == "publish" || mode == "")
}

// A selected audience needs the separate fan grant, including when a task
// created through the web UI is later resumed by an MCP user.
func withMCPFanCheck(scope oa.Scope, a provider.Access) oa.Scope {
	recheck := scope.Recheck
	scope.Recheck = func(ctx context.Context) error {
		if !slices.Contains(a.Permissions, "oa.fans.view") {
			return provider.ErrForbidden
		}
		grant := *a.MCP
		grant.Tool = "get_fan_summary"
		if err := grant.Check(ctx, a.Client); err != nil {
			return err
		}
		return recheck(ctx)
	}
	return scope
}
