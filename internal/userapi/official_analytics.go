package userapi

import (
	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"github.com/gin-gonic/gin"
)

func (a *API) registerAnalytics(register contentRegister) {
	svc := a.deps.OfficialContent
	const permission = "oa.analytics.view"
	register("GET", "/analytics/report", permission, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		return svc.Analytics(c.Request.Context(), scope)
	})
	register("POST", "/analytics/sync", permission, "oa.analytics.sync", func(c *gin.Context, scope oa.Scope) (any, error) {
		return gin.H{"accepted": true}, svc.RefreshAnalytics(c.Request.Context(), scope)
	})
}
