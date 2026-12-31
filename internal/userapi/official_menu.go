package userapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/authorizer"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
	"github.com/gin-gonic/gin"
)

func (a *API) registerOfficialMenu(g *gin.RouterGroup) {
	svc := a.deps.OfficialMenu
	if svc == nil {
		return
	}
	const base = "/tenants/:tid/authorizers/:appid/menu/"
	register := func(method, path string, perm string, handle func(*gin.Context, officialmenu.Scope) (any, error)) {
		audit := ""
		if method == "POST" {
			audit = "oa.menu." + path
		}
		a.reg(g, method, base+path, perm, audit, func(c *gin.Context) {
			if method == "POST" && c.GetHeader("X-Workspace-Request") != "1" {
				httpx.ErrorL(c, http.StatusBadRequest, "请在工作台内操作")
				return
			}
			access := provider.Current(c.Request.Context())
			q := officialmenu.Scope{TenantID: access.TenantID, AppID: access.AppID, Actor: access.Actor}
			profile, err := a.deps.OfficialContent.Profiles.GetProfile(c.Request.Context(), q.AppID)
			if err != nil {
				menuError(c, err)
				return
			}
			if profile.AppID != q.AppID {
				fail(c, authorizer.ErrNotFound)
				return
			}
			if profile.AccountType != 1 {
				menuError(c, officialcontent.ErrAccountType)
				return
			}
			q.Recheck = func(ctx context.Context) error {
				// 获取菜单锁后，使用锁内超时重新校验成员、角色、归属与分配。
				return access.Check(ctx, perm)
			}
			out, err := handle(c, q)
			if err != nil {
				menuError(c, err)
				return
			}
			httpx.OK(c, out)
		})
	}
	register("GET", "drafts", permMember, func(c *gin.Context, q officialmenu.Scope) (any, error) { return svc.Drafts(c.Request.Context(), q) })
	register("GET", "live", permMember, func(c *gin.Context, q officialmenu.Scope) (any, error) { return svc.Live(c.Request.Context(), q) })
	register("GET", "tags", permMenuEither, func(c *gin.Context, q officialmenu.Scope) (any, error) {
		tags, err := svc.Tags(c.Request.Context(), q)
		return gin.H{"tags": tags}, err
	})
	register("POST", "match", permMenuEither, func(c *gin.Context, q officialmenu.Scope) (any, error) {
		var in struct {
			UserID string `json:"user_id"`
		}
		if c.ShouldBindJSON(&in) != nil {
			return nil, officialmenu.ErrInvalidDraft
		}
		buttons, err := svc.Match(c.Request.Context(), q, in.UserID)
		return gin.H{"button": buttons}, err
	})
	register("POST", "save", permMenuManage, func(c *gin.Context, q officialmenu.Scope) (any, error) {
		var d officialmenu.Draft
		if c.ShouldBindJSON(&d) != nil {
			return nil, officialmenu.ErrInvalidDraft
		}
		return svc.Save(c.Request.Context(), q, d)
	})
	operation := func(path string, perm string, run func(context.Context, officialmenu.Scope, officialmenu.Operation) (officialmenu.State, error)) {
		register("POST", path, perm, func(c *gin.Context, q officialmenu.Scope) (any, error) {
			var op officialmenu.Operation
			if c.ShouldBindJSON(&op) != nil {
				return nil, officialmenu.ErrInvalidDraft
			}
			return run(c.Request.Context(), q, op)
		})
	}
	operation("import", permMenuManage, svc.Import)
	operation("discard", permMenuManage, svc.Discard)
	operation("publish", permMenuPublish, svc.Publish)
	operation("remove", permMenuPublish, svc.Remove)
	operation("resolve", permMenuPublish, svc.Resolve)
}

func menuError(c *gin.Context, err error) {
	var api *wxopen.APIError
	switch {
	case errors.Is(err, officialmenu.ErrInvalidDraft):
		httpx.ErrorL(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, officialmenu.ErrConflict), errors.Is(err, officialmenu.ErrPending):
		httpx.ErrorL(c, http.StatusConflict, err.Error())
	case errors.Is(err, authorizer.ErrNotFound):
		fail(c, authorizer.ErrNotFound)
	case errors.Is(err, officialcontent.ErrAccountType):
		contentError(c, officialcontent.ErrAccountType)
	case errors.Is(err, officialcontent.ErrPermission):
		contentError(c, officialcontent.ErrPermission)
	case errors.Is(err, officialcontent.ErrReauthorize), errors.Is(err, authorizer.ErrNeedReauth):
		contentError(c, officialcontent.ErrReauthorize)
	case errors.Is(err, provider.ErrForbidden), errors.Is(err, provider.ErrSession), errors.Is(err, provider.ErrUnavailable):
		fail(c, err)
	case errors.As(err, &api):
		if api.ErrCode == 61004 {
			contentError(c, err)
			return
		}
		// 微信错误原文可能回显 OpenID 或凭据。
		if wxopen.IsTokenInvalid(err) || api.ErrCode == 48001 || api.ErrCode == 48004 || api.ErrCode == 61007 {
			httpx.ErrorL(c, http.StatusForbidden, "微信未授予对应能力，请检查公众号权限或重新授权")
			return
		}
		reason := "微信菜单操作失败，请核对线上菜单。如仍失败，请联系管理员并提供请求编号 " + httpx.RequestID(c)
		switch api.ErrCode {
		case 45064:
			httpx.ErrorS(c, httpx.SubMenuMiniLink, "菜单中有小程序尚未关联当前公众号。请完成关联后再发布。（45064）")
			return
		case -1:
			reason = "微信系统繁忙，请稍后核对线上菜单再试"
		case 40016, 40023:
			reason = "菜单按钮数量不符合要求，请检查一级菜单最多 3 个、每组子菜单最多 5 个"
		case 40017, 40024:
			reason = "菜单按钮类型无效，请重新选择点击动作"
		case 40018, 40025:
			reason = "菜单名称长度不符合要求，请检查一级菜单和子菜单的名称"
		case 40019, 40026:
			reason = "菜单事件 Key 长度不符合要求，请检查点击动作中的 Key"
		case 40020, 40027:
			reason = "菜单链接无效，请检查跳转链接及小程序备用网页的地址与长度"
		case 45009, 45011:
			reason = "微信接口调用频率或次数已达上限，请稍后重试"
		case 46003:
			reason = "微信上没有此菜单，请刷新线上菜单"
		case 40003:
			reason = "OpenID 无效，请确认粉丝已关注当前公众号且 OpenID 属于此账号"
		case 40007:
			reason = "素材 ID 无效，请重新选择当前公众号的素材"
		case 40054:
			reason = "子菜单链接域名无效，请检查跳转地址"
		case 40055:
			reason = "菜单链接域名无效，请检查跳转地址"
		case 65316:
			reason = "个性化菜单跳转链接最多使用 3 个域名，请减少域名数量"
		case 65320:
			reason = "个性化菜单包含不支持的匹配条件，请仅使用粉丝标签和客户端类型"
		}
		httpx.ErrorL(c, http.StatusBadGateway, fmt.Sprintf("%s（%d）", reason, api.ErrCode))
	default:
		httpx.Fail(c, http.StatusInternalServerError, "暂时无法读取或保存公众号菜单，请稍后重试", fmt.Errorf("menu operation failed (%T)", err))
	}
}
