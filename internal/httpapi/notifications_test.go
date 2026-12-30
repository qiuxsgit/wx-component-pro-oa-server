package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestNotificationOperation(t *testing.T) {
	for path, want := range map[string]bool{"GET /subscription-notices/categories": true, "POST /template-messages/test-send": true, "PUT /template-messages/templates": false, "GET /template-messages/categories": false, "POST /subscription-notices/send": false} {
		m, p, _ := strings.Cut(path, " ")
		if operationAllowed(provider.Operation{TenantID: "1", AppID: "wx_a", Method: m, Path: "/tenants/1/authorizers/wx_a" + p}) != want {
			t.Error(path)
		}
	}
	r := New(func(context.Context) error { return nil })
	RegisterInternal(r, "ak_test", "secret", cache.NewLocal(), nil, officialreply.Handler{}, nil)
	for _, source := range []string{"session", "access_key", "fake"} {
		body := `{"source":"` + source + `","actor_id":"2","tenant_id":"1","appid":"wx_a","binding":"v","kind":"oa_template","action":"templates","payload":{}}`
		req := httptest.NewRequest(http.MethodPost, "/internal/oa/messages", strings.NewReader(body))
		if err := accesskey.NewSigner("ak_test", "secret").Sign(req, []byte(body)); err != nil {
			t.Fatal(err)
		}
		for _, want := range []int{200, 401} {
			w := httptest.NewRecorder()
			q := httptest.NewRequest("POST", "/internal/oa/messages", strings.NewReader(body))
			q.Header = req.Header.Clone()
			r.ServeHTTP(w, q)
			if w.Code != want || want == 200 && !strings.Contains(w.Body.String(), `"code":403`) {
				t.Fatal(w.Code, w.Body)
			}
		}
	}
}

func TestNotificationSignedTargetRecheck(t *testing.T) {
	const key = "ak_test"
	const secret = "secret"
	var checks, sends atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sig, err := accesskey.Parse(r.Header, time.Now())
		if err != nil || !sig.Verify(r, raw, secret) {
			t.Error("missing service signature")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/internal/oa/message-access":
			var g provider.MessageGrant
			if json.Unmarshal(raw, &g) != nil || g.ActorID != 2 || g.Source != "access_key" || g.Kind != "oa_template" || g.Action != "send" || g.TenantID != 1 || g.AppID != "wx_a" || g.Binding != "v" || g.TargetAppID != "wx_mp" || g.TargetOwnership != "v1" || strings.Contains(string(raw), "openid") {
				t.Error(string(raw))
			}
			if checks.Add(1) == 2 {
				_, _ = io.WriteString(w, `{"code":403}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":200,"data":{"verified":true,"service_account":true,"func_ids":[7]}}`)
		case "/api/v1/internal/oa/authorizer-token":
			_, _ = io.WriteString(w, `{"code":200,"data":{"access_token":"token"}}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer upstream.Close()
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"miniprogram":{"appid":"wx_mp","pagepath":"pages/a"}`) || strings.Contains(string(raw), "ownership") {
			t.Error(string(raw))
		}
		_, _ = io.WriteString(w, `{"errcode":43101,"errmsg":"sensitive"}`)
	}))
	defer wx.Close()
	client, err := provider.New(upstream.URL, key, secret)
	if err != nil {
		t.Fatal(err)
	}
	content := officialcontent.New(officialcontent.Deps{Wx: wxopen.NewClient(wxopen.WithBaseURL(wx.URL)), Tokens: provider.Tokens{Client: client}})
	r := New(func(context.Context) error { return nil })
	RegisterInternal(r, key, secret, cache.NewLocal(), content, officialreply.Handler{}, client)
	const body = `{"source":"access_key","actor_id":"2","tenant_id":"1","appid":"wx_a","binding":"v","kind":"oa_template","action":"send","target_ownership":"v1","payload":{"touser":"openid","template_id":"abc","data":{"thing1":{"value":"hello"}},"miniprogram":{"appid":"wx_mp","pagepath":"pages/a"}}}`
	for _, want := range []int{401, 403, 400} {
		req := httptest.NewRequest("POST", "/internal/oa/messages", strings.NewReader(body))
		if err := accesskey.NewSigner(key, secret).Sign(req, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if want == 401 {
			req.Header.Set("X-Timestamp", "1700000000")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		switch want {
		case 401:
			if w.Code != 401 || checks.Load() != 0 {
				t.Fatal(w.Body)
			}
		case 403:
			if !strings.Contains(w.Body.String(), `"code":403`) || checks.Load() != 2 || sends.Load() != 0 {
				t.Fatalf("scope revocation: %s checks=%d sends=%d", w.Body, checks.Load(), sends.Load())
			}
		case 400:
			if sends.Load() != 1 || w.Header().Get("X-Wechat-Errcode") != "43101" || !strings.Contains(w.Body.String(), `"subCode":40005`) || strings.Contains(w.Body.String(), "sensitive") {
				t.Fatal(w.Body)
			}
		}
	}
}
