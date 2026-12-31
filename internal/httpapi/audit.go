package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

func AuditOperation(c *gin.Context, action string) {
	a := provider.Current(c.Request.Context())
	code, sub, ok := httpx.Result(c)
	if !ok {
		code = http.StatusInternalServerError * 100
	}
	if sub != 0 {
		code = sub
	}
	auditConsole(c, a, action, code)
}
func auditConsole(c *gin.Context, a provider.Access, action string, code int) {
	data, _ := c.Get("oa.detail")
	id := httpx.RequestID(c)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
	defer cancel()
	err := a.Client.Call(ctx, "audit", gin.H{"tenant_id": strconv.FormatInt(a.TenantID, 10), "appid": a.AppID, "binding": a.Binding, "session": a.Session, "Action": action, "Detail": data, "Code": code, "RequestID": id}, &struct{}{})
	if err != nil {
		slog.Error("公众号操作日志写入失败", "request_id", id, "action", action)
	}
}
