package userapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/notification"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
	"github.com/gin-gonic/gin"
)

type messageRoute struct{ method, path, kind, action, perm string }

var messageRoutes = []messageRoute{
	{"GET", "/subscription-notices/categories", "oa_subscribe", "categories", ""},
	{"GET", "/subscription-notices/public-templates", "oa_subscribe", "public-templates", ""},
	{"GET", "/subscription-notices/keywords", "oa_subscribe", "keywords", ""},
	{"GET", "/subscription-notices/templates", "oa_subscribe", "templates", ""},
	{"GET", "/subscription-notices/targets", "oa_subscribe", "targets", "oa.subscribe.send"},
	{"POST", "/subscription-notices/templates", "oa_subscribe", "add", "oa.subscribe.manage"},
	{"POST", "/subscription-notices/templates/delete", "oa_subscribe", "delete", "oa.subscribe.manage"},
	{"POST", "/subscription-notices/test-send", "oa_subscribe", "send", "oa.subscribe.send"},
	{"GET", "/template-messages/templates", "oa_template", "templates", ""},
	{"GET", "/template-messages/targets", "oa_template", "targets", "oa.template.send"},
	{"POST", "/template-messages/templates", "oa_template", "add", "oa.template.manage"},
	{"POST", "/template-messages/templates/delete", "oa_template", "delete", "oa.template.manage"},
	{"POST", "/template-messages/test-send", "oa_template", "send", "oa.template.send"},
}

func NotificationRoute(method, path string) bool {
	for _, r := range messageRoutes {
		if r.method == method && r.path == path {
			return true
		}
	}
	return false
}

func (a *API) registerNotifications(g *gin.RouterGroup) {
	for _, r := range messageRoutes {
		a.reg(g, r.method, "/tenants/:tid/authorizers/:appid"+r.path, r.perm, "", func(c *gin.Context) {
			in, ok := r.input(c)
			if !ok {
				httpx.ErrorS(c, 40000, "通知参数无效")
				return
			}
			ctx := c.Request.Context()
			access := provider.Current(ctx)
			grant := provider.MessageGrant{TenantID: access.TenantID, AppID: access.AppID, Binding: access.Binding, Source: "session", Session: access.Session, ActorID: access.UserID}
			out, err := a.deps.Notifications.Run(ctx, access.Client, grant, in)
			detail := gin.H{"kind": r.kind, "operation": r.action, "template_id": in.AuditTemplateID(out), "result": "accepted"}
			c.Set("oa.detail", detail)
			if err != nil {
				code, msg, wxcode := notification.Failure(err)
				detail["result"] = "rejected"
				if code == httpx.SubMessageResultUnknown {
					detail["result"] = "unknown"
				}
				if wxcode != 0 {
					detail["errcode"] = wxcode
				}
				httpx.ErrorS(c, code, msg)
				return
			}
			httpx.OK(c, out.Data)
		})
	}
}

func (r messageRoute) input(c *gin.Context) (notification.Request, bool) {
	in := notification.Request{Kind: r.kind, Action: r.action, Payload: json.RawMessage("{}")}
	if r.method == http.MethodGet {
		switch r.action {
		case "public-templates":
			cat, e1 := strconv.Atoi(c.Query("category_id"))
			start, e2 := strconv.Atoi(c.DefaultQuery("start", "0"))
			limit, e3 := strconv.Atoi(c.DefaultQuery("limit", "20"))
			if e1 != nil || e2 != nil || e3 != nil {
				return in, false
			}
			in.Payload, _ = json.Marshal(gin.H{"category_id": cat, "start": start, "limit": limit})
		case "keywords":
			in.Payload, _ = json.Marshal(gin.H{"tid": c.Query("tid")})
		}
		return in, true
	}
	body := http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	if r.action == "send" {
		var req struct {
			wxopen.Notification
			Ownership string `json:"target_ownership"`
		}
		d := json.NewDecoder(body)
		d.DisallowUnknownFields()
		if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
			return in, false
		}
		in.TargetOwnership = req.Ownership
		in.Payload, _ = json.Marshal(req.Notification)
		return in, true
	}
	var err error
	in.Payload, err = io.ReadAll(body)
	return in, err == nil && json.Valid(in.Payload)
}
