package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

type analyticsRequestBody struct {
	TenantID int64  `json:"tenant_id,string"`
	AppID    string `json:"appid"`
	Binding  string `json:"ownership_binding"`
	Begin    string `json:"begin"`
	End      string `json:"end"`
	Refresh  bool   `json:"refresh"`
}

func analyticsHandler(content *officialcontent.Service, client *provider.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in analyticsRequestBody
		if json.Unmarshal(c.MustGet("signed-body").([]byte), &in) != nil || in.TenantID <= 0 || in.AppID == "" || in.Binding == "" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		begin, err := time.Parse(time.DateOnly, in.Begin)
		end, endErr := time.Parse(time.DateOnly, in.End)
		if err != nil || endErr != nil || end.Before(begin) || end.After(begin.AddDate(0, 0, 59)) || in.End >= time.Now().In(time.FixedZone("UTC+8", 8*3600)).Format(time.DateOnly) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		ctx := c.Request.Context()
		stage := "account"
		access, err := client.AccountAccess(ctx, in.TenantID, in.AppID, in.Binding)
		if err == nil {
			stage = "export"
			scope := officialcontent.Scope{TenantID: in.TenantID, AppID: in.AppID}
			var days []officialcontent.AnalyticsDay
			days, err = content.ExportAnalytics(provider.WithAccess(ctx, access), scope, begin, end, in.Refresh)
			if err == nil {
				c.JSON(http.StatusOK, gin.H{"days": days})
				return
			}
		}
		c.Header("X-Analytics-Stage", stage)
		var busy officialcontent.InputError
		if errors.As(err, &busy) {
			c.AbortWithStatus(http.StatusConflict)
			return
		}
		if errors.Is(err, provider.ErrForbidden) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.AbortWithStatus(http.StatusServiceUnavailable)
	}
}
