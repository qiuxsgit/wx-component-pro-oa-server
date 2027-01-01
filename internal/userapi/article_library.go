package userapi

import (
	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"github.com/gin-gonic/gin"
)

func (a *API) registerArticleLibrary(register contentRegister) {
	svc := a.deps.OfficialContent
	register("GET", "/board", permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		return svc.Board(c.Request.Context(), scope, oa.BoardQuery{Lane: c.Query("lane"), Q: c.Query("q"), Cursor: c.Query("cursor")})
	})
	register("GET", "/article-library", permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		offset, limit := contentPagination(c)
		return svc.ArticleLibrary(c.Request.Context(), scope, oa.LibraryQuery{Q: c.Query("q"), View: c.Query("view"), Category: c.Query("category"), Tag: c.Query("tag"), State: c.Query("state"), From: c.Query("from"), To: c.Query("to"), Order: c.Query("order"), Offset: offset, Limit: limit})
	})
	register("POST", "/article-library/organize", permMember, "oa.article.organize", func(c *gin.Context, scope oa.Scope) (any, error) {
		var in oa.Organization
		if err := bindContent(c, &in); err != nil {
			return nil, err
		}
		return gin.H{"count": len(in.Targets)}, svc.Organize(c.Request.Context(), scope, in)
	})
}
