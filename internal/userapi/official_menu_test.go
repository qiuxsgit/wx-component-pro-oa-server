package userapi

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
	"github.com/gin-gonic/gin"
)

func TestMenuErrorRedactsUserInput(t *testing.T) {
	for _, err := range []error{&wxopen.APIError{ErrCode: 40003, ErrMsg: "secret-openid"}, fmt.Errorf("secret-openid: %w", officialcontent.ErrReauthorize)} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/menu/match", nil)
		menuError(c, err)
		if strings.Contains(w.Body.String(), "secret-openid") {
			t.Fatal("sensitive data in menu response")
		}
	}
}

func TestMenuErrorReason(t *testing.T) {
	for code, reason := range map[int]string{40003: "OpenID", 40007: "素材", 40054: "子菜单链接域名", 40055: "菜单链接域名", 65316: "3 个域名", 65320: "匹配条件", 99999: "微信菜单操作失败"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/menu/match", nil)
		menuError(c, &wxopen.APIError{ErrCode: code, ErrMsg: "secret-openid"})
		body := w.Body.String()
		if !strings.Contains(body, reason) || !strings.Contains(body, fmt.Sprintf("（%d）", code)) || strings.Contains(body, "secret-openid") {
			t.Errorf("unexpected response for %d, want %s and sanitized code", code, reason)
		}
	}
}
