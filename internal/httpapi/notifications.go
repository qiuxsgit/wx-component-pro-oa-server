package httpapi

import (
	"bytes"
	"encoding/json"
	"strconv"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/notification"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

func messageHandler(content *officialcontent.Service, client *provider.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			notification.Request
			TenantID int64  `json:"tenant_id,string"`
			AppID    string `json:"appid"`
			Binding  string `json:"binding"`
			Source   string `json:"source"`
			ActorID  int64  `json:"actor_id,string"`
		}
		raw := c.MustGet("signed-body").([]byte)
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if !json.Valid(raw) || d.Decode(&in) != nil || in.TenantID <= 0 || in.ActorID <= 0 || in.Binding == "" || !appIDPattern.MatchString(in.AppID) {
			httpx.ErrorS(c, 40000, "通知请求无效")
			return
		}
		if in.Source != "admin" && (in.Source != "access_key" || in.Action != "send") {
			httpx.ErrorS(c, 40301, "通知来源或操作无效")
			return
		}
		grant := provider.MessageGrant{TenantID: in.TenantID, AppID: in.AppID, Binding: in.Binding, Source: in.Source, ActorID: in.ActorID}
		svc := notification.Service{WX: content.Wx, Tokens: content.Tokens}
		out, err := svc.Run(c.Request.Context(), client, grant, in.Request)
		if err != nil {
			code, msg, wechat := notification.Failure(err)
			if wechat != 0 {
				c.Header("X-Wechat-Errcode", strconv.Itoa(wechat))
			}
			httpx.ErrorS(c, code, msg)
			return
		}
		httpx.OK(c, out.Data)
	}
}
