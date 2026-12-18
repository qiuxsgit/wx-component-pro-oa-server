package httpapi

import (
	"errors"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func RegisterKeys(g *gin.RouterGroup, keys *openkey.Service, p *provider.Client) {
	manage := g.Group("/access-keys", func(c *gin.Context) {
		if !Operator(c).CanManageKeys || c.Request.Method != http.MethodGet && c.GetHeader("X-Workspace-Request") != "1" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "access_denied"})
			return
		}
		c.Next()
	})
	manage.GET("", func(c *gin.Context) {
		list, err := keys.List(c.Request.Context(), c.Param("tid"), c.Param("appid"))
		if err != nil {
			keyError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": list, "binding_changed_ids": changedKeys(list, Operator(c).Binding)})
	})
	manage.POST("", func(c *gin.Context) {
		var in openkey.Config
		if !ReadObject(c, &in, "name", "oauth", "jssdk", "callback_url", "allowed_origins", "expires_at", "client_public_key") {
			return
		}
		ctx, tid, appID := c.Request.Context(), c.Param("tid"), c.Param("appid")
		binding := ""
		if in.OAuth || in.JSSDK {
			// Both OA features use the same WeChat web-services permission set.
			capability := "jssdk"
			if in.OAuth {
				capability = "oauth"
			}
			authorization, err := p.Account(ctx, tid, appID, capability, Operator(c).Binding)
			if err != nil {
				keyError(c, err)
				return
			}
			binding = authorization.Binding
			cookie, err := c.Request.Cookie(sessionCookie)
			if err != nil {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
				return
			}
			// Recheck the actor after reading the body and any slow provider lookup.
			operator, err := p.Session(ctx, tid, appID, cookie.Value)
			if err != nil {
				keyError(c, err)
				return
			}
			if !operator.CanManageKeys || operator.Binding != binding || operator.OperatorID != Operator(c).OperatorID {
				keyError(c, provider.ErrForbidden)
				return
			}
		}
		issued, err := keys.Create(ctx, tid, appID, Operator(c).OperatorID, binding, in)
		if err != nil {
			keyError(c, err)
			return
		}
		c.JSON(http.StatusCreated, issued)
	})
	manage.POST("/:id/revoke", func(c *gin.Context) {
		if err := keys.Revoke(c.Request.Context(), c.Param("tid"), c.Param("appid"), Operator(c).OperatorID, c.Param("id")); err != nil {
			keyError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{})
	})
}

func keyError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, provider.ErrSession):
		c.JSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
	case errors.Is(err, openkey.ErrConfig):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
	case errors.Is(err, provider.ErrForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": "access_denied"})
	case errors.Is(err, openkey.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
	}
}

func ReadObject(c *gin.Context, dst any, fields ...string) bool {
	body, err := jsonBody(c)
	if err != nil || openkey.DecodeObject(body, dst, fields...) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return false
	}
	return true
}

func jsonBody(c *gin.Context) ([]byte, error) {
	kind, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || kind != "application/json" || params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8") {
		return nil, openkey.ErrConfig
	}
	return openkey.ReadBody(c.Writer, c.Request)
}

func changedKeys(keys []openkey.Key, binding string) []string {
	ids := []string{}
	for _, key := range keys {
		if key.Binding != binding {
			ids = append(ids, key.ID)
		}
	}
	return ids
}
