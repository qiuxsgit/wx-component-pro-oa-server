package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/gin-gonic/gin"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

const sessionCookie = "wxcp_user_session"

var appIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

type Sessions interface {
	Session(context.Context, string, string, string) (provider.Operator, error)
}

// RegisterOperator binds all operator actions to the current account and a live provider session.
func RegisterOperator(r *gin.Engine, sessions Sessions) *gin.RouterGroup {
	g := r.Group("/api/oa/v1/tenants/:tid/authorizers/:appid", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		tid, appID := c.Param("tid"), c.Param("appid")
		id, err := strconv.ParseInt(tid, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != tid || !appIDPattern.MatchString(appID) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
			return
		}
		cookie, err := c.Request.Cookie(sessionCookie)
		if err != nil || cookie.Value == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
			return
		}
		operator, err := sessions.Session(c.Request.Context(), tid, appID, cookie.Value)
		switch {
		case errors.Is(err, provider.ErrSession):
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
		case errors.Is(err, provider.ErrForbidden):
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "access_denied"})
		case err != nil:
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		default:
			if operator.SessionMaxAge > 0 {
				http.SetCookie(c.Writer, &http.Cookie{Name: sessionCookie, Value: cookie.Value, Path: "/", Secure: true, HttpOnly: true,
					SameSite: http.SameSiteLaxMode, MaxAge: operator.SessionMaxAge})
			}
			c.Set("oa.operator", operator)
			c.Next()
		}
	})
	g.GET("/context", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"operator_id": Operator(c).OperatorID, "can_manage_keys": Operator(c).CanManageKeys, "accounts": Operator(c).Accounts})
	})
	return g
}

func Operator(c *gin.Context) provider.Operator {
	return c.MustGet("oa.operator").(provider.Operator)
}
