package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

// RegisterInternal receives only signed, non-replayed provider requests on internal routes.
func RegisterInternal(r *gin.Engine, key, secret string, mc cache.Cache, content *officialcontent.Service, replies officialreply.Handler, images officialcontent.ImageJobs, client *provider.Client) {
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
	g.POST("/image-provider", signedHandler(func(ctx context.Context, in struct{ TaskID string }) (any, error) {
		provider, disabled, err := images.ToAPIsWebhookProvider(ctx, in.TaskID)
		return gin.H{"Provider": provider, "Disabled": disabled}, err
	}))
	g.POST("/image-receipt", signedHandler(func(ctx context.Context, in struct {
		Provider int64
		Event    string
		Task     oaedit.ToAPIsImageTask
	}) (any, error) {
		return struct{}{}, images.ReceiveToAPIsWebhook(ctx, in.Provider, in.Event, in.Task)
	}))
	g.POST("/reconcile", signedHandler(func(ctx context.Context, in struct{ Limit int }) (any, error) { return images.Reconcile(ctx, in.Limit) }))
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
