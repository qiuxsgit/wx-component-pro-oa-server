package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

// Check the account-specific restrictions before invoking the shared AI runtime.
func authorizeWriting(c *gin.Context, a provider.Access) bool {
	if !slices.Contains(a.Permissions, "oa.content.manage") {
		httpx.ErrorS(c, 40301, "无权编辑公众号内容")
		return false
	}
	if c.Request.Method == http.MethodDelete {
		return true
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	var request struct {
		Operation string
		Platform  bool
	}
	if err != nil || json.Unmarshal(body, &request) != nil {
		httpx.ErrorL(c, 400, "内容格式无效或过长")
		return false
	}
	if !request.Platform && request.Operation != "compose" && len(a.FuncIDs) > 0 && !slices.Contains(a.FuncIDs, 11) && !slices.Contains(a.FuncIDs, 100) {
		httpx.ErrorL(c, 403, "公众号草稿权限不可用")
		return false
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	return true
}
