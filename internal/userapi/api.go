// Package userapi serves OA operations after the provider has verified the session.
package userapi

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/authorizer"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/notification"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

const (
	permMember        = ""
	permContentManage = "oa.content.manage"
	permPublish       = "oa.publish"
	permMenuManage    = "oa.menu.manage"
	permMenuPublish   = "oa.menu.publish"
	permMenuEither    = "menu-either"
	permReplyManage   = "oa.reply.manage"
)

type Deps struct {
	Notifications   notification.Service
	OfficialContent *officialcontent.Service
	OfficialMenu    *officialmenu.Service
	OfficialImages  *officialcontent.ImageJobs
	OfficialReply   *officialreply.Repository
	Audit           func(*gin.Context, string)
}

type API struct{ deps Deps }

func New(deps Deps) http.Handler {
	a := API{deps}
	router := gin.New()
	g := router.Group("")
	a.registerOfficialContent(g)
	a.registerNotifications(g)
	a.registerOfficialMenu(g)
	a.registerMiniLinks(g)
	a.registerOfficialReply(g)
	return router
}

func (a *API) reg(g *gin.RouterGroup, method, path, perm, action string, handle gin.HandlerFunc) {
	if method != http.MethodGet && action == "" {
		action = perm
	}
	g.Handle(method, path, func(c *gin.Context) {
		id := rand.Text()
		c.Set(httpx.RequestIDKey, id)
		c.Header("X-Request-ID", id)
		access := provider.Current(c.Request.Context())
		if access.UserID <= 0 {
			fail(c, provider.ErrSession)
			return
		}
		if access.TenantID <= 0 || c.Param("tid") != strconv.FormatInt(access.TenantID, 10) || c.Param("appid") != access.AppID || access.Binding == "" {
			fail(c, authorizer.ErrNotFound)
			return
		}
		if action != "" && a.deps.Audit != nil {
			defer a.deps.Audit(c, action)
		}
		allowed := perm == permMember || slices.Contains(access.Permissions, perm)
		if perm == permMenuEither {
			allowed = slices.Contains(access.Permissions, permMenuManage) || slices.Contains(access.Permissions, permMenuPublish)
		}
		if !allowed {
			fail(c, provider.ErrForbidden)
			return
		}
		handle(c)
	})
}

func aiCapability(ctx context.Context) officialcontent.Capability {
	if provider.Current(ctx).AIAvailable {
		return officialcontent.Capability{Available: true}
	}
	return officialcontent.Capability{Reason: "not_configured"}
}

func positiveID(s string) (int64, bool) {
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0 && s[0] != '+'
}

func fail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, provider.ErrSession):
		httpx.ErrorS(c, 40101, "请重新登录")
	case errors.Is(err, provider.ErrForbidden):
		httpx.ErrorS(c, 40301, "无权执行此操作")
	case errors.Is(err, authorizer.ErrNotFound):
		httpx.ErrorS(c, httpx.SubNotFound, "微信账号不存在")
	case errors.Is(err, provider.ErrUnavailable):
		httpx.ErrorL(c, http.StatusServiceUnavailable, "服务商暂不可用，请稍后重试")
	default:
		httpx.Fail(c, http.StatusInternalServerError, "操作失败，请稍后重试", err)
	}
}
