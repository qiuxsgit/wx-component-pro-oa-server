package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestUnionIDLookup(t *testing.T) {
	const body = `{"tenant_id":"17","appid":"wx1","ownership_binding":"11","binding_id":"2","open_appid":"wxOpen","openid":"o"}`
	const path = "/internal/oa/unionid"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch string(b) {
		case `{"tenant_id":"17","appid":"wx1","capability":"operations","binding":"11"}`:
			_, _ = io.WriteString(w, `{"code":403}`)
		case `{"tenant_id":"17","appid":"wx1","capability":"operations","binding":"12"}`:
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"wxComp","binding":"12","open_account":{"state":"bound","binding_id":"3","open_appid":"wxOpen"}}}`)
		case `{"tenant_id":"17","appid":"wx1","capability":"operations","binding":"13"}`:
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"wxComp","binding":"14"}}`)
		default:
			t.Error("wrong account scope")
		}
	}))
	defer server.Close()
	client, err := provider.New(server.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	router := New(func(context.Context) error { return nil })
	RegisterInternal(router, "ak_test", "test-only", cache.NewLocal(), nil, officialreply.Handler{}, client)
	for _, tc := range []struct {
		ownership string
		code      int
		result    string
	}{
		{"11", 200, `{"status":"forbidden"}`},
		{"12", 200, `{"status":"changed"}`},
		{"13", 503, ""},
	} {
		payload := strings.Replace(body, "11", tc.ownership, 1)
		req := httptest.NewRequest("POST", path, nil)
		check := func(code int, result string) {
			t.Helper()
			q := httptest.NewRequest("POST", path, strings.NewReader(payload))
			q.Header = req.Header.Clone()
			w := httptest.NewRecorder()
			router.ServeHTTP(w, q)
			if w.Code != code || w.Body.String() != result {
				t.Errorf("unexpected result %d", w.Code)
			}
		}
		check(401, "")
		if err := accesskey.NewSigner("ak_test", "test-only").Sign(req, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		check(tc.code, tc.result)
		check(401, "")
	}
}
