package userapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/notification"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
	"github.com/gin-gonic/gin"
)

func TestNotificationSession(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/message-access":
			var g provider.MessageGrant
			if json.NewDecoder(r.Body).Decode(&g) != nil || g.Source != "session" || g.Session != "ref" || g.ActorID != 9 || g.Kind != "oa_subscribe" || g.Action != "send" {
				t.Error(g)
			}
			_, _ = io.WriteString(w, `{"code":200,"data":{"verified":true,"service_account":true,"func_ids":[89]}}`)
		case "/api/v1/internal/oa/authorizer-token":
			_, _ = io.WriteString(w, `{"code":200,"data":{"access_token":"token"}}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer upstream.Close()
	calls := 0
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; _, _ = io.WriteString(w, `{"errcode":0}`) }))
	defer wx.Close()
	client, err := provider.New(upstream.URL, "ak_test", "secret")
	if err != nil {
		t.Fatal(err)
	}
	var audit string
	router := New(Deps{Notifications: notification.Service{WX: wxopen.NewClient(wxopen.WithBaseURL(wx.URL)), Tokens: provider.Tokens{Client: client}}, Audit: func(c *gin.Context, action string) {
		detail, _ := c.Get("oa.detail")
		raw, _ := json.Marshal(detail)
		audit = action + string(raw)
	}})
	a := provider.Access{TenantID: 1, AppID: "wx_a", UserID: 9, Session: "ref", Client: client, Binding: "v", Permissions: []string{"oa.subscribe.manage"}}
	call := func(body string, want string) {
		req := httptest.NewRequest("POST", "/tenants/1/authorizers/wx_a/subscription-notices/test-send", strings.NewReader(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(provider.WithAccess(req.Context(), a)))
		if !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Body)
		}
	}
	const body = `{"touser":"openid","template_id":"abc","data":{"thing1":{"value":"hello"}}}`
	call(body, `"code":403`)
	a.Permissions = []string{"oa.subscribe.send"}
	for _, extra := range []string{`"kind":"oa_template"`, `"lang":"zh_CN"`, `"page":"test"`, `"url":"https://example.com","miniprogram":{"appid":"wx_mp","pagepath":"p"},"target_ownership":"1"`} {
		call("{"+extra+","+body[1:], `"code":400`)
	}
	call(body, `"accepted":true`)
	if calls != 1 || strings.Contains(audit, "openid") || strings.Contains(audit, "hello") || !strings.Contains(audit, "abc") || !strings.Contains(audit, "accepted") {
		t.Fatal(calls, audit)
	}
}
