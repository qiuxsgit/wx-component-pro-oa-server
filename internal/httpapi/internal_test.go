package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
)

func TestInternalReplySignatureAndReplay(t *testing.T) {
	const key, secret = "ak_test", "test-only-signing-secret"
	const body = `{"TenantID":42,"Binding":"123","Message":{"AuthorizerAppid":"wx_a","MsgType":"text","FromUserName":"from","ToUserName":"to","Content":"HELLO"}}`
	calls := 0
	handler := officialreply.Handler{Load: func(_ context.Context, tid int64, app, binding string) (officialreply.Config, error) {
		calls++
		if tid != 42 || app != "wx_a" || binding != "123" {
			t.Fatal("scope lost")
		}
		return officialreply.Config{Enabled: true, Rules: []officialreply.Rule{{Enabled: true, Trigger: "exact", Keywords: []string{"hello"}, Reply: officialreply.Reply{Type: "text", Content: "reply"}}}}, nil
	}}
	r := New(func(context.Context) error { return nil })
	RegisterInternal(r, key, secret, cache.NewLocal(), nil, handler, nil)
	req := httptest.NewRequest(http.MethodPost, "/internal/oa/reply", nil)
	check := func(h http.Header, b string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		q := httptest.NewRequest(http.MethodPost, "/internal/oa/reply", strings.NewReader(b))
		q.Header = h.Clone()
		r.ServeHTTP(w, q)
		if w.Code != want || want == 200 && (!strings.Contains(w.Body.String(), "Reply") || strings.Contains(w.Body.String(), "null")) {
			t.Fatalf("reply: %d %s", w.Code, w.Body)
		}
	}
	check(req.Header, body, 401)
	if err := accesskey.NewSigner(key, secret).Sign(req, []byte(body)); err != nil {
		t.Fatal(err)
	}
	check(req.Header, body+" ", 401)
	check(req.Header, body, 200)
	check(req.Header, body, 401)
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestImageCallbacksRemoved(t *testing.T) {
	r := New(func(context.Context) error { return nil })
	RegisterInternal(r, "ak_test", "test-only", cache.NewLocal(), nil, officialreply.Handler{}, nil)
	for _, path := range []string{"image-provider", "image-receipt", "reconcile"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/internal/oa/"+path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s still routed: %d", path, w.Code)
		}
	}
}
