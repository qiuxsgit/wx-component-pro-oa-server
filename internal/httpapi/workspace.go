package httpapi

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

func WorkspaceRoutes(content *officialcontent.Service, client *provider.Client) func(*gin.RouterGroup) {
	return func(g *gin.RouterGroup) {
		read := func(permission string, handle func(*gin.Context, officialcontent.TopicScope) (any, error)) gin.HandlerFunc {
			return func(c *gin.Context) {
				op := Workspace(c)
				if !positiveID(op.OperatorID) || permission != "" && !slices.Contains(op.Permissions, permission) {
					keyError(c, provider.ErrForbidden)
					return
				}
				data, err := handle(c, topicScope(c, client))
				if err != nil {
					workspaceError(c, err)
					return
				}
				c.JSON(http.StatusOK, data)
			}
		}
		g.GET("/overview", read("", func(c *gin.Context, scope officialcontent.TopicScope) (any, error) {
			return content.Overview(c.Request.Context(), scope, Workspace(c).Permissions)
		}))
		g.GET("/performance", read("oa.analytics.view", func(c *gin.Context, scope officialcontent.TopicScope) (any, error) {
			return content.Performance(c.Request.Context(), scope)
		}))
		g.GET("/topics/:id", read("oa.content.manage", func(c *gin.Context, scope officialcontent.TopicScope) (any, error) {
			if !positiveID(c.Param("id")) {
				return nil, officialcontent.ErrNotFound
			}
			id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
			return content.GetTopic(c.Request.Context(), scope, id)
		}))
		g.GET("/drafts/:id/topic", read("oa.content.manage", func(c *gin.Context, scope officialcontent.TopicScope) (any, error) {
			if !positiveID(c.Param("id")) {
				return nil, officialcontent.ErrNotFound
			}
			id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
			return content.DraftTopic(c.Request.Context(), scope, c.Query("appid"), id)
		}))
		write := func(action string, handle func(*gin.Context, officialcontent.TopicScope) (any, string, error)) gin.HandlerFunc {
			return func(c *gin.Context) {
				op := Workspace(c)
				scope := topicScope(c, client)
				if !positiveID(op.OperatorID) || !slices.Contains(op.Permissions, "oa.content.manage") {
					keyError(c, provider.ErrForbidden)
					c.Set("oa.detail", gin.H{"action": action})
					auditConsole(c, provider.Access{TenantID: scope.TenantID, Client: client, Session: c.GetString("oa.session")}, "oa.workspace.denied", http.StatusForbidden)
					return
				}
				data, app, err := handle(c, scope)
				if err != nil {
					workspaceError(c, err)
				} else if data != nil {
					c.JSON(http.StatusOK, data)
				}
				auditAction := action
				if app == "" && (action == "oa.plan.start" || action == "oa.plan.date") {
					c.Set("oa.detail", gin.H{"action": action})
					auditAction = "oa.workspace.denied"
				}
				auditConsole(c, provider.Access{TenantID: scope.TenantID, AppID: app, Binding: scope.Bindings[app], Client: client, Session: c.GetString("oa.session")}, auditAction, c.Writer.Status())
			}
		}
		save := func(c *gin.Context, scope officialcontent.TopicScope) (any, string, error) {
			id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
			if c.Request.Method == http.MethodPatch && !positiveID(c.Param("id")) {
				return nil, "", officialcontent.ErrNotFound
			}
			var in officialcontent.TopicInput
			if !ReadObject(c, &in, "title", "notes", "links", "plans", "version") {
				return nil, "", nil
			}
			topic, err := content.SaveTopic(c.Request.Context(), scope, id, in)
			if err == nil {
				c.Set("oa.detail", gin.H{"topic_id": strconv.FormatInt(topic.ID, 10)})
			}
			return topic, "", err
		}
		g.POST("/topics", write("oa.topic.create", save))
		g.PATCH("/topics/:id", write("oa.topic.update", save))
		g.POST("/plans/:id/start", write("oa.plan.start", func(c *gin.Context, scope officialcontent.TopicScope) (any, string, error) {
			if !positiveID(c.Param("id")) {
				return nil, "", officialcontent.ErrNotFound
			}
			id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
			p, err := content.StartPlan(c.Request.Context(), scope, id)
			c.Set("oa.detail", gin.H{"plan_id": c.Param("id")})
			return gin.H{"draft_id": strconv.FormatInt(p.DraftID, 10), "appid": p.AppID}, p.AppID, err
		}))
		g.PUT("/plans/date", write("oa.plan.date", func(c *gin.Context, scope officialcontent.TopicScope) (any, string, error) {
			var in officialcontent.PlanDate
			if !ReadObject(c, &in, "id", "draft_id", "appid", "date", "version") {
				return nil, "", nil
			}
			p, err := content.SetPlanDate(c.Request.Context(), scope, in)
			if err == nil {
				c.Set("oa.detail", gin.H{"plan_id": strconv.FormatInt(p.ID, 10)})
			}
			return p, p.AppID, err
		}))
	}
}

func topicScope(c *gin.Context, client *provider.Client) officialcontent.TopicScope {
	op := Workspace(c)
	tid, _ := strconv.ParseInt(c.Param("tid"), 10, 64)
	uid, _ := strconv.ParseInt(op.OperatorID, 10, 64)
	scope := officialcontent.TopicScope{TenantID: tid, UserID: uid, Bindings: map[string]string{}}
	for _, a := range op.Accounts {
		scope.Bindings[a.AppID] = a.Binding
	}
	bindings := scope.Bindings
	if op.Role == "admin" || op.Role == "owner" {
		scope.CanTakeOver = func(creator int64) (bool, error) {
			refreshed, err := client.WorkspaceSession(c.Request.Context(), c.Param("tid"), c.GetString("oa.session"), strconv.FormatInt(creator, 10))
			if err != nil {
				return false, err
			}
			if refreshed.OperatorID != op.OperatorID || !refreshed.CanTakeOver || len(refreshed.Accounts) != len(bindings) {
				return false, nil
			}
			for _, a := range refreshed.Accounts {
				if bindings[a.AppID] != a.Binding {
					return false, nil
				}
			}
			return true, nil
		}
	}
	if app := c.Query("appid"); app != "" {
		scope.Account = app
		binding := scope.Bindings[app]
		scope.Bindings = map[string]string{}
		if binding != "" {
			scope.Bindings[app] = binding
		}
	}
	return scope
}

func workspaceError(c *gin.Context, err error) {
	var input officialcontent.InputError
	switch {
	case errors.Is(err, officialcontent.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
	case errors.As(err, &input):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request", "message": input.Error()})
	case errors.Is(err, officialcontent.ErrRevision):
		c.JSON(http.StatusConflict, gin.H{"error": "version_conflict", "message": "记录已更新，请刷新后再操作"})
	case errors.Is(err, officialcontent.ErrDraftBusy):
		c.JSON(http.StatusConflict, gin.H{"error": "draft_busy", "message": "该稿件已有发布任务"})
	default:
		keyError(c, err)
	}
}
