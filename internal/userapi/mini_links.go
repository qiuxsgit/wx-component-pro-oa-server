package userapi

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
	"github.com/gin-gonic/gin"
)

const miniManage = "oa.miniprogram.manage"

var miniAppID = regexp.MustCompile(`^wx[a-zA-Z0-9]{16}$`)

func MiniLinkRoute(method, rel string) bool {
	return method == "GET" && rel == "/mini-links" || method == "POST" && (rel == "/mini-links/link" || rel == "/mini-links/unlink")
}

func (a *API) registerMiniLinks(g *gin.RouterGroup) {
	if a.deps.OfficialContent == nil {
		return
	}
	const base = "/tenants/:tid/authorizers/:appid/mini-links"
	a.reg(g, "GET", base, permMember, "", a.miniLinks)
	a.reg(g, "POST", base+"/link", miniManage, "oa.miniprogram.link", a.miniLinks)
	a.reg(g, "POST", base+"/unlink", miniManage, "oa.miniprogram.unlink", a.miniLinks)
}

func (a *API) miniLinks(c *gin.Context) {
	ctx := c.Request.Context()
	access := provider.Current(ctx)
	if !slices.Contains(access.FuncIDs, 33) {
		httpx.ErrorL(c, 403, "公众号未授权「小程序关联管理」，请重新授权并勾选该权限。")
		return
	}
	svc := a.deps.OfficialContent
	var in struct {
		AppID  string `json:"appid"`
		Notify bool   `json:"notify_users"`
		Show   bool   `json:"show_profile"`
	}
	write := c.Request.Method == http.MethodPost
	if write {
		if c.GetHeader("X-Workspace-Request") != "1" || c.ShouldBindJSON(&in) != nil || !miniAppID.MatchString(in.AppID) || in.AppID == access.AppID {
			httpx.ErrorL(c, 400, "请在工作台选择小程序或填写正确的小程序 AppID。")
			return
		}
		key, id := "oa:mini-links:"+access.AppID+":"+in.AppID, rand.Text()
		ok, err := svc.Cache.SetNX(ctx, key, id, time.Minute)
		if err != nil {
			httpx.ErrorL(c, 503, "暂时无法提交申请，请稍后刷新关联状态。")
			return
		}
		if !ok {
			httpx.ErrorL(c, 409, "正在处理该小程序的申请，请稍后刷新关联状态。")
			return
		}
		defer func() {
			release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_ = svc.Cache.ReleaseLock(release, key, id)
		}()
	}
	token, err := svc.Tokens.Token(ctx, access.AppID)
	if err != nil {
		miniLinkError(c, "获取公众号授权", err, false)
		return
	}
	items, err := svc.Wx.MiniLinks(ctx, token)
	if err != nil {
		miniLinkError(c, "查询关联状态", err, false)
		return
	}
	if !write {
		httpx.OK(c, gin.H{"items": items})
		return
	}
	unlink := strings.HasSuffix(c.FullPath(), "/unlink")
	found := false
	for _, item := range items {
		if item.AppID != in.AppID {
			continue
		}
		found = true
		if unlink && item.Status != 1 || !unlink && item.Status != 3 {
			httpx.ErrorL(c, 409, "该小程序已关联、等待确认或状态待核实，请刷新关联列表。")
			return
		}
	}
	if unlink && !found {
		httpx.ErrorL(c, 409, "未查到已关联的小程序，请刷新关联列表。")
		return
	}
	if err := access.Check(ctx, miniManage); err != nil {
		fail(c, err)
		return
	}
	action := "发起关联"
	if unlink {
		action = "申请解除关联"
		err = svc.Wx.UnlinkMiniProgram(ctx, token, in.AppID)
	} else {
		err = svc.Wx.LinkMiniProgram(ctx, token, in.AppID, in.Notify, in.Show)
	}
	if err != nil {
		miniLinkError(c, action, err, true)
		return
	}
	httpx.NoData(c)
}

func miniLinkError(c *gin.Context, action string, err error, write bool) {
	var api *wxopen.APIError
	if !errors.As(err, &api) {
		if errors.Is(err, provider.ErrForbidden) || errors.Is(err, provider.ErrSession) {
			fail(c, err)
			return
		}
		if write {
			httpx.ErrorS(c, httpx.SubMiniLinkUnknown, action+"结果未知，请刷新核对关联状态，避免重复提交。")
			return
		}
		httpx.ErrorL(c, 502, action+"失败，请稍后重试。")
		return
	}
	if api.ErrCode == 61004 {
		contentError(c, err)
		return
	}
	reason := miniLinkReasons[api.ErrCode]
	if wxopen.IsTokenInvalid(err) || api.ErrCode == 48001 || api.ErrCode == 61007 || api.ErrCode == 48004 {
		reason = "请核对公众号授权和「小程序关联管理」权限。"
	}
	if reason == "" {
		reason = "请先核对关联状态，若仍失败请联系管理员并提供请求编号 " + httpx.RequestID(c) + "。"
	}
	httpx.ErrorL(c, 502, fmt.Sprintf("%s失败。%s（%d）", action, reason, api.ErrCode))
}

var miniLinkReasons = map[int]string{
	-1:    "微信系统繁忙，请稍后刷新再试。",
	40013: "请检查小程序 AppID 是否正确。",
	45009: "已达到微信接口调用上限，请稍后再试。",
	45011: "请求过于频繁，请稍后再试。",
	89007: "小程序本月被关联的名额已用完，请下月再试。",
	89008: "海外小程序暂不支持关联，请选择其他小程序。",
	89009: "小程序关联数量已达上限，请核对现有关联。",
	89010: "已发送关联邀请，请刷新查看确认进度。",
	89011: "小程序正在「附近的小程序」中展示，请先取消展示。",
	89012: "门店、小店小程序不支持解除关联，请核对小程序类型。",
	89013: "小程序已被封禁，请联系小程序管理员。",
	89015: "已关联该小程序，请刷新关联列表。",
	89016: "公众号本月关联相同主体的名额已用完，请下月再试。",
	89017: "公众号本月关联不同主体的名额已用完，请下月再试。",
	89035: "已从微信公众平台发起申请，请等待小程序管理员确认。",
	89245: "小程序已关闭关联。请联系小程序管理员在微信公众平台打开「允许公众号关联此小程序」。",
}
