package userapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/filestorage"
	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

func (a *API) registerPlatformDrafts(register contentRegister) {
	service := a.deps.OfficialContent
	const root = "/platform-drafts"
	write := func(method, path, audit string, run contentAction) {
		register(method, path, permContentManage, audit, run)
	}
	register("GET", root, permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		offset, limit := contentPagination(c)
		items, total, err := service.ListPlatformDrafts(c.Request.Context(), scope, offset, limit, c.Query("query"))
		return gin.H{"items": items, "total": total}, err
	})
	register("GET", root+"/:id", permMember, "", platformDraftAction(service.GetPlatformDraft))
	register("GET", root+"/:id/changes", permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		c.Header("Cache-Control", "private, no-store")
		return service.PlatformDraftChanges(c.Request.Context(), scope, id, c.Query("revision"))
	})
	write("POST", root, "oa.platform_draft.create", func(c *gin.Context, scope oa.Scope) (any, error) {
		var body struct {
			Article oa.PlatformArticleInput `json:"article"`
		}
		if err := bindArticle(c, &body); err != nil {
			return nil, err
		}
		return service.CreatePlatformArticle(c.Request.Context(), scope, body.Article)
	})
	write("PATCH", root+"/:id", "oa.platform_draft.update", func(*gin.Context, oa.Scope) (any, error) {
		return nil, oa.InputError("已改为按篇保存，请保留本地输入后刷新页面")
	})
	write("POST", root+"/:id/articles", "oa.platform_draft.article.add", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		var body struct {
			Article  oa.PlatformArticleInput `json:"article"`
			Revision string                  `json:"revision"`
			BeforeID string                  `json:"before_id"`
		}
		if err := bindArticle(c, &body); err != nil {
			return nil, err
		}
		return service.AddPlatformArticle(c.Request.Context(), scope, id, body.Revision, body.BeforeID, body.Article)
	})
	write("PATCH", root+"/:id/articles/:article_id", "oa.platform_draft.article.update", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		var body struct {
			Article         oa.PlatformArticleInput `json:"article"`
			ArticleRevision string                  `json:"article_revision"`
		}
		if err := bindArticle(c, &body); err != nil {
			return nil, err
		}
		return service.UpdatePlatformArticle(c.Request.Context(), scope, id, c.Param("article_id"), body.ArticleRevision, body.Article)
	})
	write("DELETE", root+"/:id/articles/:article_id", "oa.platform_draft.article.remove", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		if c.Request.ContentLength != 0 {
			return nil, oa.InputError("移除单篇时请勿提交文章内容")
		}
		return service.RemovePlatformArticle(c.Request.Context(), scope, id, c.Param("article_id"), c.Query("revision"))
	})
	write("POST", root+"/:id/copy", "oa.platform_draft.copy", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		var body struct {
			ArticleIDs []string `json:"article_ids"`
		}
		if err := bindContent(c, &body); err != nil {
			return nil, err
		}
		return service.CopyPlatformDraft(c.Request.Context(), scope, id, body.ArticleIDs)
	})
	write("POST", root+"/import-wechat", "oa.platform_draft.import", func(c *gin.Context, scope oa.Scope) (any, error) {
		var body struct {
			MediaID  string `json:"media_id"`
			Revision string `json:"revision"`
			Indices  []int  `json:"indices"`
		}
		if err := bindContent(c, &body); err != nil {
			return nil, err
		}
		return service.ImportPlatformDraft(c.Request.Context(), scope, body.MediaID, body.Revision, body.Indices)
	})
	write("POST", root+"/:id/push", "oa.platform_draft.push", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		var body struct {
			Revision string `json:"revision"`
			MCPPush  string `json:"mcp_push"`
		}
		if err := bindContent(c, &body); err != nil {
			return nil, err
		}
		if body.MCPPush != "" {
			ctx := c.Request.Context()
			if err := provider.Current(ctx).ConfirmMCPPush(ctx, body.MCPPush, id, body.Revision); err != nil {
				return nil, err
			}
		}
		return service.PushPlatformDraft(c.Request.Context(), scope, id, body.Revision)
	})
	write("POST", root+"/:id/push/resolve", "oa.platform_draft.push.resolve", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		var body struct {
			MediaID string `json:"media_id"`
		}
		if err := bindContent(c, &body); err != nil {
			return nil, err
		}
		return service.ResolvePlatformPush(c.Request.Context(), scope, id, body.MediaID)
	})
	write("POST", "/draft-assets/prepare", "oa.draft_asset.prepare", func(c *gin.Context, scope oa.Scope) (any, error) {
		var input filestorage.Request
		if err := bindContent(c, &input); err != nil {
			return nil, err
		}
		c.Header("Cache-Control", "private, no-store")
		return service.PrepareDraftAsset(c.Request.Context(), scope, input)
	})
	write("POST", "/draft-assets", "oa.draft_asset.upload", func(c *gin.Context, scope oa.Scope) (any, error) {
		var receipt filestorage.Receipt
		if err := bindContent(c, &receipt); err != nil {
			return nil, err
		}
		return service.ConfirmDraftAsset(c.Request.Context(), scope, receipt)
	})
	register("GET", "/draft-assets/:id", permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		fetch := c.Query("use") == "fetch"
		address, err := service.DraftAssetURL(c.Request.Context(), scope, id, fetch)
		if err != nil {
			return nil, err
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("Referrer-Policy", "no-referrer")
		if fetch {
			return gin.H{"url": address}, nil
		}
		c.Header("Location", address)
		c.Status(http.StatusFound)
		c.Writer.WriteHeaderNow()
		return nil, nil
	})
}

func platformDraftAction(run func(context.Context, oa.Scope, int64) (oa.PlatformDraft, error)) contentAction {
	return func(c *gin.Context, scope oa.Scope) (any, error) {
		id, ok := positiveID(c.Param("id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		return run(c.Request.Context(), scope, id)
	}
}

func bindArticle(c *gin.Context, body any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(body) != nil || decoder.Decode(new(any)) != io.EOF {
		return oa.InputError("请仅提交当前文章，旧版编辑器请保留输入后刷新")
	}
	return nil
}
