package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
	"github.com/gin-gonic/gin"
)

// RegisterInternal receives only signed, non-replayed provider requests on internal routes.
func RegisterInternal(r *gin.Engine, key, secret string, mc cache.Cache, content *officialcontent.Service, replies officialreply.Handler, client *provider.Client, menu ...*officialmenu.Service) {
	g := r.Group("/internal/oa", noStore, func(c *gin.Context) {
		sig, err := accesskey.Parse(c.Request.Header, time.Now())
		if err != nil || sig.Key != key || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
			c.AbortWithStatus(401)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
		if err != nil || !sig.Verify(c.Request, body, secret) {
			c.AbortWithStatus(401)
			return
		}
		ok, err := mc.SetNX(c.Request.Context(), "wxcp:oa:provider-nonce:"+sig.Key+":"+sig.Nonce, "1", accesskey.NonceTTL)
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		if !ok {
			c.AbortWithStatus(401)
			return
		}
		c.Set("signed-body", body)
		c.Next()
	})
	if len(menu) > 0 {
		g.POST("/mcp", mcpHandler(content, menu[0], replies, client))
	}
	g.POST("/messages", messageHandler(content, client))
	g.POST("/analytics", analyticsHandler(content, client))
	g.POST("/unionid", signedHandler(func(ctx context.Context, in unionRequest) (any, error) {
		return lookupUnionID(ctx, client, content, in)
	}))
	g.POST("/publish/run-due", func(c *gin.Context) {
		// Only the signed scan may outlive the ordinary 70s server write timeout.
		if err := http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(245 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			c.AbortWithStatus(503)
			return
		}
		signedHandler(func(ctx context.Context, _ struct{}) (any, error) {
			return content.RunPublishDue(ctx, client.TaskAccess)
		})(c)
	})
	g.POST("/publish", signedHandler(func(ctx context.Context, in callback.Message) (any, error) {
		if in.AuthorizerAppid == "" || len(in.Raw) == 0 {
			return nil, officialcontent.ErrNotFound
		}
		return struct{}{}, content.Handle(ctx, &in)
	}))
	g.POST("/fans", signedHandler(func(ctx context.Context, in struct {
		TenantID int64
		Binding  string
		Message  callback.Message
	}) (any, error) {
		scope := officialcontent.Scope{TenantID: in.TenantID, AppID: in.Message.AuthorizerAppid}
		if scope.AppID == "" || scope.TenantID <= 0 || in.Binding == "" {
			return nil, officialcontent.ErrNotFound
		}
		a, err := client.AccountAccess(ctx, scope.TenantID, scope.AppID, in.Binding)
		if err != nil {
			return nil, err
		}
		return struct{}{}, content.HandleFanEvent(provider.WithAccess(ctx, a), scope, &in.Message)
	}))
	g.POST("/reply", signedHandler(func(ctx context.Context, in struct {
		TenantID int64
		Binding  string
		Message  callback.Message
	}) (any, error) {
		reply, err := replies.HandleWithReply(ctx, &in.Message, in.TenantID, in.Binding)
		return gin.H{"Reply": reply}, err
	}))

}

func signedHandler[T any](handle func(context.Context, T) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in T
		if err := json.Unmarshal(c.MustGet("signed-body").([]byte), &in); err != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		data, err := handle(c.Request.Context(), in)
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		c.JSON(200, data)
	}
}

type unionRequest struct {
	TenantID  int64  `json:"tenant_id,string"`
	AppID     string `json:"appid"`
	Ownership string `json:"ownership_binding"`
	BindingID string `json:"binding_id"`
	OpenAppID string `json:"open_appid"`
	OpenID    string `json:"openid"`
}

func lookupUnionID(ctx context.Context, client *provider.Client, content *officialcontent.Service, in unionRequest) (any, error) {
	if in.TenantID <= 0 || in.AppID == "" || in.Ownership == "" || in.BindingID == "" || in.OpenAppID == "" || in.OpenID == "" {
		return gin.H{"status": "forbidden"}, nil
	}
	a, err := client.AccountAccess(ctx, in.TenantID, in.AppID, in.Ownership)
	var value string
	if err == nil {
		o := a.OpenAccount
		if !o.Bound() || o.BindingID != in.BindingID || o.OpenAppID != in.OpenAppID {
			return gin.H{"status": "changed"}, nil
		}
		value, err = content.LookupUnionID(provider.WithAccess(ctx, a), officialcontent.Scope{TenantID: in.TenantID, AppID: in.AppID}, in.OpenID)
	}
	switch {
	case errors.Is(err, provider.ErrForbidden), errors.Is(err, officialcontent.ErrPermission):
		return gin.H{"status": "forbidden"}, nil
	case errors.Is(err, officialcontent.ErrUnionBindingChanged):
		return gin.H{"status": "changed"}, nil
	case errors.Is(err, unionidentity.ErrConflict):
		return gin.H{"status": "conflict"}, nil
	case err != nil:
		return nil, err
	case value == "":
		return gin.H{"status": "missing"}, nil
	default:
		return gin.H{"status": "found", "unionid": value}, nil
	}
}
