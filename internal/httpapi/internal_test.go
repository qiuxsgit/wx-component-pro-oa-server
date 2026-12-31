package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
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

func TestPublishTriggerRequiresSignature(t *testing.T) {
	r := New(func(context.Context) error { return nil })
	RegisterInternal(r, "ak_test", "secret", cache.NewLocal(), nil, officialreply.Handler{}, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/internal/oa/publish/run-due", strings.NewReader("{}")))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
}

func TestPublishTriggerReportsModeAndRejectsReplay(t *testing.T) {
	const key, secret, path = "ak_test", "secret", "/internal/oa/publish/run-due"
	r := New(func(context.Context) error { return nil })
	content := officialcontent.New(officialcontent.Deps{Jobs: officialcontent.NewRepository(testdb.Open(t), nil)})
	RegisterInternal(r, key, secret, cache.NewLocal(), content, officialreply.Handler{}, nil)
	header := httptest.NewRequest("POST", path, nil)
	if err := accesskey.NewSigner(key, secret).Sign(header, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{200, 401} {
		req := httptest.NewRequest("POST", path, strings.NewReader("{}"))
		req.Header = header.Header.Clone()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || want == 200 && !strings.Contains(w.Body.String(), `"mode":"internal"`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
