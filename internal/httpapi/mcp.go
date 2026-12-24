package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
	"github.com/yuin/goldmark"
)

type mcpRequest struct {
	provider.MCPGrant
	RequestID string          `json:"request_id"`
	Approved  bool            `json:"approved,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

func mcpHandler(s *oa.Service, menus *officialmenu.Service, replies officialreply.Handler, client *provider.Client) gin.HandlerFunc {
	return signedHandler(func(ctx context.Context, in mcpRequest) (any, error) {
		data, err := in.run(ctx, client, s, menus, replies, in.Arguments)
		slog.InfoContext(ctx, "OA MCP", "request_id", in.RequestID, "tool", in.Tool, "token_id", in.TokenID,
			"user_id", in.UserID, "tenant_id", in.TenantID, "appid", in.AppID, "success", err == nil)
		if err != nil {
			var input oa.InputError
			reason := "OA_OPERATION_FAILED"
			switch {
			case errors.Is(err, provider.ErrForbidden):
				reason = "FORBIDDEN"
			case errors.Is(err, oa.ErrRevision), errors.Is(err, oa.ErrPublishRace), errors.Is(err, officialmenu.ErrConflict), errors.Is(err, officialreply.ErrConflict):
				reason = "REVISION_CONFLICT"
			case errors.Is(err, oa.ErrPermission), errors.Is(err, oa.ErrReauthorize):
				reason = "WECHAT_PERMISSION_REQUIRED"
			case errors.Is(err, aicredit.ErrQuoteChanged):
				reason = "QUOTE_CHANGED"
			case errors.Is(err, aicredit.ErrInsufficient):
				reason = "INSUFFICIENT_CREDITS"
			case errors.Is(err, aicredit.ErrDuplicate):
				reason = "DUPLICATE_REQUEST"
			case errors.Is(err, officialmenu.ErrPending):
				reason = "MENU_REVIEW_REQUIRED"
			case errors.Is(err, officialmenu.ErrInvalidDraft):
				reason = "INVALID_MENU"
			case errors.Is(err, oa.ErrDraftBusy):
				reason = "DRAFT_LOCKED"
			case errors.Is(err, oa.ErrManagedDraft):
				reason = "MANAGED_DRAFT"
			case errors.Is(err, oa.ErrNotFound):
				reason = "NOT_FOUND"
			case errors.As(err, &input):
				reason = "INVALID_ARGUMENTS: " + string(input)
			}
			return gin.H{"error": reason}, nil
		}
		return gin.H{"data": data}, nil
	})
}

func (in mcpRequest) run(ctx context.Context, client *provider.Client, s *oa.Service, menus *officialmenu.Service, replies officialreply.Handler, raw json.RawMessage) (any, error) {
	if in.TokenID <= 0 || in.TenantID <= 0 || in.UserID <= 0 || in.AppID == "" || in.Binding == "" || in.Version <= 0 {
		return nil, provider.ErrForbidden
	}
	a, err := client.TaskAccess(ctx, in.TenantID, in.UserID, in.AppID, in.Binding)
	if err != nil {
		return nil, err
	}
	a.MCP = &in.MCPGrant
	ctx = provider.WithAccess(ctx, a)
	scope := oa.Scope{TenantID: a.TenantID, AppID: a.AppID, Recheck: func(ctx context.Context) error { return in.Check(ctx, client) }}
	if err = scope.Recheck(ctx); err != nil {
		return nil, err
	}
	var args draftArgs
	if json.Unmarshal(raw, &args) != nil || args.AppID != a.AppID || args.Offset < 0 || args.Offset > 1000000 || args.Limit < 0 || args.Limit > 50 {
		return nil, oa.InputError("参数不正确")
	}
	if args.Limit == 0 {
		args.Limit = 20
	}
	switch in.Tool {
	case "list_platform_drafts":
		items, total, err := s.ListPlatformDrafts(ctx, scope, args.Offset, args.Limit, args.Query)
		return gin.H{"items": items, "total": total}, err
	case "get_platform_draft", "check_platform_draft", "push_platform_draft", "get_draft_push_status":
		return args.read(ctx, s, scope, in.Tool)
	case "list_wechat_drafts":
		page, err := s.ListDrafts(ctx, a.AppID, args.Offset, min(args.Limit, 20))
		if err != nil {
			return nil, err
		}
		items := []gin.H{}
		for _, entry := range page.Items {
			link, current, err := s.PlatformDraftLink(ctx, scope, entry.MediaID)
			if errors.Is(err, oa.ErrManagedDraft) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if _, err = s.ActiveJob(ctx, scope, entry.MediaID); errors.Is(err, oa.ErrDraftBusy) {
				continue
			} else if err != nil {
				return nil, err
			}
			item := gin.H{"media_id": entry.MediaID, "updated_at": entry.Update, "articles": mcpNews(entry.Content.Articles, false)}
			if link > 0 {
				item["platform_draft_id"] = strconv.FormatInt(link, 10)
				item["platform_current"] = current
			}
			items = append(items, item)
		}
		return gin.H{"items": items}, nil
	case "get_wechat_draft":
		draft, err := s.GetDraft(ctx, a.AppID, args.MediaID)
		if err != nil {
			return nil, err
		}
		if err = s.DraftStatus(ctx, scope, &draft); err != nil {
			return nil, err
		}
		draft.Articles = mcpNews(draft.Articles, true)
		return draft, nil
	case "create_platform_draft", "update_platform_article", "add_platform_article", "copy_platform_draft", "import_wechat_draft":
		if !slices.Contains(a.Permissions, "oa.content.manage") {
			return nil, provider.ErrForbidden
		}
		return args.write(ctx, s, scope, in.Tool)
	default:
		return mcpAction(ctx, s, menus, replies, scope, in.Tool, in.Approved, raw)
	}
}

type draftArgs struct {
	AppID           string                  `json:"appid"`
	DraftID         int64                   `json:"draft_id,string"`
	Revision        string                  `json:"revision"`
	ArticleID       string                  `json:"article_id"`
	ArticleRevision string                  `json:"article_revision"`
	BeforeID        string                  `json:"before_id"`
	Article         oa.PlatformArticleInput `json:"article"`
	ArticleIDs      []string                `json:"article_ids"`
	MediaID         string                  `json:"media_id"`
	Indices         []int                   `json:"indices"`
	Limit, Offset   int
	Query           string
}

func (a draftArgs) read(ctx context.Context, s *oa.Service, scope oa.Scope, name string) (any, error) {
	d, err := s.ReadPlatformDraft(ctx, scope, a.DraftID)
	if err != nil {
		return nil, err
	}
	if name == "get_platform_draft" {
		if a.ArticleID != "" {
			idx := slices.IndexFunc(d.Articles, func(p oa.PlatformArticle) bool { return p.ID == a.ArticleID })
			if idx < 0 {
				return nil, oa.ErrNotFound
			}
			d.Articles = d.Articles[idx : idx+1]
		}
		return d, nil
	}
	out := gin.H{"id": strconv.FormatInt(d.ID, 10), "revision": d.Revision, "pushed_revision": d.PushedRevision, "wechat_state": d.WechatState, "locked": d.Locked, "failed_article_id": d.FailedArticleID, "push_error": d.PushError, "wechat_media_id": d.WechatMediaID}
	if name == "get_draft_push_status" {
		return out, nil
	}
	missing := map[string][]string{}
	for _, p := range d.Articles {
		if strings.TrimSpace(p.Title) == "" {
			missing[p.ID] = append(missing[p.ID], "title")
		}
		if strings.TrimSpace(p.Content) == "" {
			missing[p.ID] = append(missing[p.ID], "content")
		}
		if p.CoverAssetID == "" && p.ThumbMediaID == "" {
			missing[p.ID] = append(missing[p.ID], "cover")
		}
	}
	out["missing"] = missing
	if name == "push_platform_draft" {
		if d.Revision != a.Revision {
			return nil, oa.ErrRevision
		}
		if d.Locked || slices.Contains([]string{"pushing", "unknown", "publishing", "publish_unknown", "pending"}, d.WechatState) {
			return nil, oa.ErrDraftBusy
		}
		if len(missing) > 0 {
			return nil, oa.InputError("请调用 check_platform_draft 核对缺少内容的篇目")
		}
	}
	changes, err := s.PlatformDraftChanges(ctx, scope, d.ID, d.Revision)
	if err != nil {
		return nil, err
	}
	out["articles"] = changes.Articles
	return out, nil
}

func (a draftArgs) write(ctx context.Context, s *oa.Service, scope oa.Scope, name string) (any, error) {
	switch name {
	case "copy_platform_draft":
		return s.CopyPlatformDraft(ctx, scope, a.DraftID, a.ArticleIDs)
	case "import_wechat_draft":
		if _, _, err := s.PlatformDraftLink(ctx, scope, a.MediaID); err != nil {
			return nil, err
		}
		if _, err := s.ActiveJob(ctx, scope, a.MediaID); err != nil {
			return nil, err
		}
		return s.ImportPlatformDraft(ctx, scope, a.MediaID, a.Revision, a.Indices)
	}
	if len(a.Article) == 0 {
		return nil, oa.InputError("请提供当前篇的修改字段")
	}
	if raw, ok := a.Article["markdown"]; ok {
		var text string
		if string(raw) == "null" || json.Unmarshal(raw, &text) != nil || a.Article["content"] != nil {
			return nil, oa.InputError("请在 Markdown 和 HTML 中选择一种正文格式")
		}
		var html bytes.Buffer
		if err := goldmark.Convert([]byte(text), &html); err != nil {
			return nil, err
		}
		delete(a.Article, "markdown")
		a.Article["content"], _ = json.Marshal(html.String())
	}
	if a.Article["quote"] != nil || a.Article["replacement"] != nil {
		var quote, replacement string
		if name != "update_platform_article" || a.Article["content"] != nil || json.Unmarshal(a.Article["quote"], &quote) != nil || string(a.Article["replacement"]) == "null" || json.Unmarshal(a.Article["replacement"], &replacement) != nil {
			return nil, oa.InputError("请提供唯一原文和替换文本")
		}
		article, err := a.currentArticle(ctx, s, scope)
		if err != nil {
			return nil, err
		}
		body, err := oa.ReplaceArticleText(article.Content, quote, replacement)
		if err != nil {
			return nil, err
		}
		delete(a.Article, "quote")
		delete(a.Article, "replacement")
		a.Article["content"], _ = json.Marshal(body)
	}
	if err := scope.Recheck(ctx); err != nil {
		return nil, err
	}
	switch name {
	case "create_platform_draft":
		return s.CreatePlatformArticle(ctx, scope, a.Article)
	case "add_platform_article":
		return s.AddPlatformArticle(ctx, scope, a.DraftID, a.Revision, a.BeforeID, a.Article)
	default:
		return s.UpdatePlatformArticle(ctx, scope, a.DraftID, a.ArticleID, a.ArticleRevision, a.Article)
	}
}

func (a draftArgs) currentArticle(ctx context.Context, s *oa.Service, scope oa.Scope) (oa.PlatformArticle, error) {
	d, err := s.ReadPlatformDraft(ctx, scope, a.DraftID)
	if err != nil {
		return oa.PlatformArticle{}, err
	}
	idx := slices.IndexFunc(d.Articles, func(p oa.PlatformArticle) bool { return p.ID == a.ArticleID })
	if idx < 0 {
		return oa.PlatformArticle{}, oa.ErrNotFound
	}
	if d.Articles[idx].ArticleRevision != a.ArticleRevision {
		return oa.PlatformArticle{}, oa.ErrRevision
	}
	return d.Articles[idx], nil
}
