package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestSignedMCPChecksGrantAndBinding(t *testing.T) {
	const key, secret = "ak_test", "local-test-key-value-is-not-real"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sig, err := accesskey.Parse(r.Header, time.Now())
		if err != nil || !sig.Verify(r, raw, secret) {
			t.Error("missing signature")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/internal/oa/task-access":
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"operator_id":"2","binding":"5","func_ids":[11]}}`)
		case "/api/v1/internal/oa/mcp-access":
			var in mcpRequest
			if json.Unmarshal(raw, &in) != nil || in.AppID != "wxA" || in.UserID != 2 || in.TenantID != 1 || in.Binding != "5" || in.Tool != "get_oa_capabilities" || in.Version != 4 || len(in.Arguments) > 0 {
				t.Error(string(raw))
			}
			if in.TokenID != 3 {
				_, _ = fmt.Fprint(w, `{"code":403}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"code":200,"data":{}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	client, err := provider.New(upstream.URL, key, secret)
	if err != nil {
		t.Fatal(err)
	}
	r := New(nil)
	RegisterInternal(r, key, secret, cache.NewLocal(), oa.New(oa.Deps{Profiles: client}), officialreply.Handler{}, client, nil)
	for _, test := range []struct {
		token  string
		expect string
	}{{"3", `"draft":{"available":true`}, {"6", `"error":"FORBIDDEN"`}} {
		body := fmt.Sprintf(`{"tenant_id":"1","user_id":"2","token_id":"%s","version":4,"appid":"wxA","binding":"5","tool":"get_oa_capabilities","arguments":{"appid":"wxA"}}`, test.token)
		req := httptest.NewRequest("POST", "/internal/oa/mcp", strings.NewReader(body))
		if err = accesskey.NewSigner(key, secret).Sign(req, []byte(body)); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), test.expect) {
			t.Fatal(w.Code, w.Body)
		}
	}
}

func TestMCPApprovedReplyIsSignedRecheckedAndNotReplayed(t *testing.T) {
	const key, secret = "ak_test", "local-test-key-value-is-not-real"
	var checks atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/task-access":
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"operator_id":"2","binding":"5","permissions":["oa.reply.manage"]}}`)
		case "/api/v1/internal/oa/mcp-access":
			var check mcpRequest
			if json.NewDecoder(r.Body).Decode(&check) != nil || check.TokenID != 3 || check.Tool != "update_auto_reply" || check.Approved || len(check.Arguments) > 0 {
				t.Error("wrong grant recheck")
			}
			checks.Add(1)
			_, _ = fmt.Fprint(w, `{"code":200,"data":{}}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer upstream.Close()
	client, err := provider.New(upstream.URL, key, secret)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	handler := officialreply.Handler{Save: func(_ context.Context, _ int64, _, _ string, cfg officialreply.Config) (officialreply.Config, error) {
		writes++
		cfg.Version++
		return cfg, nil
	}}
	router := New(nil)
	RegisterInternal(router, key, secret, cache.NewLocal(), nil, handler, client, nil)
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	for _, approved := range []bool{false, true} {
		body := fmt.Sprintf(`{"tenant_id":"1","user_id":"2","token_id":"3","version":4,"appid":"wxA","binding":"5","tool":"update_auto_reply","request_id":"approval-event","approved":%t,"arguments":{"appid":"wxA","config":{"version":2,"enabled":true,"rules":[{"name":"hello","enabled":true,"trigger":"subscribe","reply":{"type":"text","content":"private-text"}}]}}}`, approved)
		req := httptest.NewRequest("POST", "/internal/oa/mcp", strings.NewReader(body))
		if err = accesskey.NewSigner(key, secret).Sign(req, []byte(body)); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		want := `"error":"FORBIDDEN"`
		if approved {
			want = `"version":3`
		}
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Code, w.Body)
		}
		replay := httptest.NewRequest("POST", "/internal/oa/mcp", strings.NewReader(body))
		replay.Header = req.Header.Clone()
		w = httptest.NewRecorder()
		router.ServeHTTP(w, replay)
		if w.Code != 401 {
			t.Fatal("replayed signed command", w.Code)
		}
	}
	if writes != 1 || checks.Load() != 3 {
		t.Fatal(writes, checks.Load())
	}
	if !strings.Contains(log.String(), "approval-event") || strings.Contains(log.String(), "private-text") {
		t.Fatal(log.String())
	}
}
