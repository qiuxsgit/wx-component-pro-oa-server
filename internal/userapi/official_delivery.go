package userapi

import (
	"context"

	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

const permMass = "oa.mass.send"
const permDeleteNews = "oa.publish.delete"

func publicationScope(ctx context.Context, scope oa.Scope, mode, kind string) oa.Scope {
	a := provider.Current(ctx)
	key := permPublish
	if mode == "mass" {
		key = permMass
	}
	scope.Recheck = func(ctx context.Context) error {
		if kind == "filter" || kind == "openids" {
			if err := a.Check(ctx, "oa.fans.view"); err != nil {
				return err
			}
		}
		return a.Check(ctx, key)
	}
	return scope
}

func (a *API) registerDelivery(register contentRegister) {
	svc := a.deps.OfficialContent
	register("POST", "/publish-audience", permMass, "oa.mass.estimate", func(c *gin.Context, scope oa.Scope) (any, error) {
		var in oa.Audience
		if err := bindContent(c, &in); err != nil {
			return nil, err
		}
		n, batches, err := svc.AudienceEstimate(c.Request.Context(), scope, in)
		return gin.H{"count": n, "batches": batches}, err
	})
	register("GET", "/mass-settings", permMember, "", func(c *gin.Context, scope oa.Scope) (any, error) {
		return svc.MassSettings(c.Request.Context(), scope)
	})
	register("POST", "/mass-settings", permMember, "oa.mass.settings", func(c *gin.Context, scope oa.Scope) (any, error) {
		var in oa.Settings
		if err := bindContent(c, &in); err != nil {
			return nil, err
		}
		ctx := c.Request.Context()
		access := provider.Current(ctx)
		if in.Contacts == nil && in.Speed == nil && in.AllowReprint == nil {
			return nil, provider.ErrForbidden
		}
		scope.Recheck = func(ctx context.Context) error {
			if in.Contacts != nil {
				if err := access.Check(ctx, permContentManage); err != nil {
					return err
				}
			}
			if in.Speed != nil || in.AllowReprint != nil {
				return access.Check(ctx, permMass)
			}
			return nil
		}
		return svc.ChangeSettings(ctx, scope, in)
	})
	register("POST", "/mass-preview", permContentManage, "oa.mass.preview", func(c *gin.Context, scope oa.Scope) (any, error) {
		var in oa.PreviewInput
		if err := bindContent(c, &in); err != nil {
			return nil, err
		}
		return gin.H{}, svc.PreviewDraft(c.Request.Context(), scope, in)
	})
	register("POST", "/publish-jobs/:job_id/action", permMember, "oa.publish.action", func(c *gin.Context, scope oa.Scope) (any, error) {
		var in oa.JobControl
		if err := bindContent(c, &in); err != nil {
			return nil, err
		}
		id, ok := positiveID(c.Param("job_id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		ctx := c.Request.Context()
		j, err := svc.GetPublishJob(ctx, scope, id)
		if err != nil {
			return nil, err
		}
		return svc.ControlPublication(ctx, publicationScope(ctx, scope, j.Mode, ""), id, in)
	})
	type deletion struct {
		ArticleID string `json:"article_id"`
		Index     *int   `json:"index"`
	}
	register("POST", "/publish-jobs/:job_id/delete", permDeleteNews, "oa.publish.delete", func(c *gin.Context, scope oa.Scope) (any, error) {
		var in deletion
		if err := bindContent(c, &in); err != nil || in.Index == nil {
			return nil, oa.InputError("请选择删除范围")
		}
		id, ok := positiveID(c.Param("job_id"))
		if !ok {
			return nil, oa.ErrNotFound
		}
		return svc.DeletePublication(c.Request.Context(), scope, id, *in.Index)
	})
	register("POST", "/published/delete", permDeleteNews, "oa.publish.delete", func(c *gin.Context, scope oa.Scope) (any, error) {
		var in deletion
		if err := bindContent(c, &in); err != nil || in.Index == nil {
			return nil, oa.InputError("请选择删除范围")
		}
		return gin.H{}, svc.DeleteArticle(c.Request.Context(), scope, in.ArticleID, *in.Index)
	})
}
