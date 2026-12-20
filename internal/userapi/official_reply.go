package userapi

import (
	"errors"
	"net/http"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

func (a *API) registerOfficialReply(g *gin.RouterGroup) {
	repo := a.deps.OfficialReply
	if repo == nil {
		return
	}
	const path = "/tenants/:tid/authorizers/:appid/auto-reply"
	a.reg(g, "GET", path, permMember, "", func(c *gin.Context) {
		access := provider.Current(c.Request.Context())
		cfg, err := repo.Get(c.Request.Context(), access.TenantID, access.AppID, access.Binding)
		if err != nil {
			fail(c, err)
			return
		}
		httpx.OK(c, cfg)
	})
	a.reg(g, "PUT", path, permReplyManage, "", func(c *gin.Context) {
		var cfg officialreply.Config
		if c.GetHeader("X-Workspace-Request") != "1" || c.ShouldBindJSON(&cfg) != nil {
			httpx.ErrorL(c, 400, "请在工作台内提交完整的规则")
			return
		}
		if err := cfg.Validate(); err != nil {
			httpx.ErrorL(c, 400, err.Error())
			return
		}
		access := provider.Current(c.Request.Context())
		saved, err := repo.Save(c.Request.Context(), access.TenantID, access.AppID, access.Binding, cfg)
		if errors.Is(err, officialreply.ErrConflict) {
			httpx.ErrorL(c, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			fail(c, err)
			return
		}
		httpx.OK(c, saved)
	})
	a.reg(g, "POST", path+"/match", permMember, "oa.reply.match", func(c *gin.Context) {
		var in struct {
			Version int    `json:"version"`
			Kind    string `json:"kind"`
			Value   string `json:"value"`
		}
		if c.GetHeader("X-Workspace-Request") != "1" || c.ShouldBindJSON(&in) != nil || in.Kind == "" {
			httpx.ErrorL(c, 400, "请在工作台内选择测试消息")
			return
		}
		access := provider.Current(c.Request.Context())
		cfg, err := repo.Get(c.Request.Context(), access.TenantID, access.AppID, access.Binding)
		if err != nil {
			fail(c, err)
			return
		}
		if in.Version != cfg.Version {
			httpx.ErrorL(c, http.StatusConflict, officialreply.ErrConflict.Error())
			return
		}
		httpx.OK(c, gin.H{"index": cfg.Match(in.Kind, in.Value)})
	})
}
