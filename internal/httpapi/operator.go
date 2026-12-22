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

func operatorRoutes(group *gin.RouterGroup, sessions Sessions) *gin.RouterGroup {
	g := group.Group("/tenants/:tid/authorizers/:appid", func(c *gin.Context) {
		name := sessionCookie
		if raw, ok := c.Get("oa.origins"); ok {
			name = oaCookie
			if c.Request.Method != http.MethodGet && (c.GetHeader("Origin") != raw.(Origins).OA || c.GetHeader("X-Workspace-Request") != "1") {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "access_denied"})
				return
			}
		}
		tid, appID := c.Param("tid"), c.Param("appid")
		id, err := strconv.ParseInt(tid, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != tid || !appIDPattern.MatchString(appID) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
			return
		}
		cookie, err := c.Request.Cookie(name)
		if err != nil || cookie.Value == "" || name == oaCookie && !authState.MatchString(cookie.Value) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
			return
		}
		operator, err := sessions.Session(c.Request.Context(), tid, appID, cookie.Value)
		switch {
		case errors.Is(err, provider.ErrSession):
			if name == oaCookie {
				setHostCookie(c, name, "", -1)
			}
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
		case errors.Is(err, provider.ErrForbidden):
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "access_denied"})
		case err != nil:
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		default:
			if operator.SessionMaxAge > 0 {
				setHostCookie(c, name, cookie.Value, operator.SessionMaxAge)
			}
			c.Set("oa.operator", operator)
			c.Set("oa.session", cookie.Value)
			c.Next()
		}
	})
	g.GET("/context", func(c *gin.Context) {
		op := Operator(c)
		c.JSON(http.StatusOK, gin.H{
			"permissions": op.Permissions, "operator_id": op.OperatorID, "can_manage_keys": op.CanManageKeys, "accounts": op.Accounts,
			"nickname": op.Nickname, "phone_masked": op.PhoneMasked, "workspace_name": op.WorkspaceName,
		})
	})
	return g
}

func Operator(c *gin.Context) provider.Operator {
	return c.MustGet("oa.operator").(provider.Operator)
}
