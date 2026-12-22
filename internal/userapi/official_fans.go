package userapi

import (
	"slices"

	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

func (a *API) registerFans(register func(string, string, string, string, contentAction)) {
	svc := a.deps.OfficialContent
	const view = "oa.fans.view"
	const manage = "oa.fans.manage"
	register("POST", "/fans/list", view, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		var q oa.FanFilter
		if err := bindContent(c, &q); err != nil {
			return nil, err
		}
		return svc.Fans(c.Request.Context(), scope, q)
	})
	register("GET", "/fans/tags", permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		ctx := c.Request.Context()
		p := provider.Current(ctx).Permissions
		native := !slices.Contains(p, view) && !slices.Contains(p, manage)
		if native && !slices.Contains(p, "oa.mass.send") {
			return nil, provider.ErrForbidden
		}
		return svc.FanTags(ctx, scope, native)
	})
	register("GET", "/fans/logs", permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		ctx := c.Request.Context()
		p := provider.Current(ctx).Permissions
		if !slices.Contains(p, view) && !slices.Contains(p, manage) {
			return nil, provider.ErrForbidden
		}
		return svc.FanLogs(ctx, scope)
	})
	register("POST", "/fans/change", manage, "oa.fans.change", func(c *gin.Context, scope oa.Scope) (any, error) {
		var input oa.FanChange
		if err := bindContent(c, &input); err != nil {
			return nil, err
		}
		ctx := c.Request.Context()
		if (input.Action == "edit" || input.Action == "add" || input.Action == "remove") && !slices.Contains(provider.Current(ctx).Permissions, view) {
			return nil, provider.ErrForbidden
		}
		return svc.ChangeFans(ctx, scope, input)
	})
	register("POST", "/fans/sync", manage, "oa.fans.sync", func(c *gin.Context, scope oa.Scope) (any, error) {
		if err := svc.StartFanSync(c.Request.Context(), scope); err != nil {
			return nil, err
		}
		return gin.H{"accepted": true}, nil
	})
}
