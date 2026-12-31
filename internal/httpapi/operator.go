package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

var appIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

type Sessions interface {
	WorkspaceSession(context.Context, string, string, string) (provider.Workspace, error)
	Session(context.Context, string, string, string) (provider.Operator, error)
}

func operatorRoutes(group *gin.RouterGroup, sessions Sessions, register ...func(*gin.RouterGroup)) *gin.RouterGroup {
	tenant := group.Group("/tenants/:tid", func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && (c.GetHeader("Origin") != c.MustGet("oa.origins").(Origins).OA || c.GetHeader("X-Workspace-Request") != "1") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "access_denied"})
			return
		}
		tid := c.Param("tid")
		appID, accountRoute := c.Params.Get("appid")
		if !positiveID(tid) || accountRoute && !appIDPattern.MatchString(appID) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
			return
		}
		cookie, err := c.Request.Cookie(oaCookie)
		if err != nil || !authState.MatchString(cookie.Value) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
			return
		}
		var age int
		if !accountRoute {
			var op provider.Workspace
			op, err = sessions.WorkspaceSession(c.Request.Context(), tid, cookie.Value, "")
			age = op.SessionMaxAge
			c.Set("oa.workspace", op)
		} else {
			var op provider.Operator
			op, err = sessions.Session(c.Request.Context(), tid, appID, cookie.Value)
			age = op.SessionMaxAge
			c.Set("oa.operator", op)
		}
		switch {
		case errors.Is(err, provider.ErrSession):
			setHostCookie(c, oaCookie, "", -1)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session_expired"})
		case errors.Is(err, provider.ErrForbidden):
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "access_denied"})
		case err != nil:
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		default:
			if age > 0 {
				setHostCookie(c, oaCookie, cookie.Value, age)
			}
			c.Set("oa.session", cookie.Value)
			c.Next()
		}
	})
	workspace := tenant.Group("/workspace")
	workspace.GET("/context", func(c *gin.Context) {
		op := Workspace(c)
		accounts := make([]provider.Account, 0, len(op.Accounts))
		for _, a := range op.Accounts {
			accounts = append(accounts, a.Account)
		}
		c.JSON(http.StatusOK, gin.H{"operator_id": op.OperatorID, "workspace_name": op.WorkspaceName, "role": op.Role, "permissions": op.Permissions, "accounts": accounts})
	})
	for _, routes := range register {
		routes(workspace)
	}
	g := tenant.Group("/authorizers/:appid")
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

func Workspace(c *gin.Context) provider.Workspace {
	return c.MustGet("oa.workspace").(provider.Workspace)
}
