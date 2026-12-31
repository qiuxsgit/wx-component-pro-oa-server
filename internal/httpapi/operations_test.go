package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"github.com/gin-gonic/gin"
)

type operationSession struct{ *handoffPlatform }

func (operationSession) Session(context.Context, string, string, string) (provider.Operator, error) {
	return provider.Operator{OperatorID: "7", Binding: "revision", Permissions: []string{"oa.content.manage"}}, nil
}

func TestOperations(t *testing.T) {
	ref := strings.Repeat("a", 64)
	const oa = "https://oa.example.com"
	const secret = "test-only service credential"
	const account = "/tenants/42/authorizers/wx_a"
	const prefix = "/api/oa/v1" + account + "/operations"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		sig, parseErr := accesskey.Parse(r.Header, time.Now())
		if err != nil || parseErr != nil || !sig.Verify(r, body, secret) || r.URL.Path != "/api/v1/internal/oa/operations" || r.Header.Get("Cookie") != "" {
			t.Error("invalid signed request")
		}
		var op provider.Operation
		if json.Unmarshal(body, &op) != nil || op.TenantID != "42" || op.AppID != "wx_a" || op.Binding != "revision" || op.Session != ref || op.Headers["Authorization"] != "" {
			t.Error("invalid scope")
		}
		w.Header().Set("Set-Cookie", "unexpected=1")
		switch op.Path {
		case account + "/ai":
			if op.Method != "POST" || string(op.Body) != "{}" || op.Headers["X-AI-Run-ID"] != "run" {
				t.Error("invalid AI request")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {}\n\n")
		default:
			t.Errorf("unexpected path %q", op.Path)
		}
	}))
	defer upstream.Close()
	client, err := provider.New(upstream.URL, "ak_test", secret)
	if err != nil {
		t.Fatal(err)
	}
	engine := New(func(context.Context) error { return nil })
	RegisterOperations(RegisterConsole(engine, operationSession{&handoffPlatform{origins: Origins{Console: "https://console.example.com", OA: oa}}}), client, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != account+"/content/materials/file?media_id=1&type=voice" || r.Header.Get("Range") != "bytes=0-1" || provider.Current(r.Context()).Binding != "revision" {
			t.Error("invalid local resource request")
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Content-Range", "bytes 0-1/20")
		w.WriteHeader(206)
		_, _ = w.Write([]byte{0, 255})
	}))
	for _, tc := range []struct {
		method, path string
		write        bool
		status       int
		body         string
	}{
		{"POST", account + "/content/ai", true, 200, "data: {}\n\n"},
		{"GET", account + "/content/materials/file?media_id=1&type=voice", false, 206, "\x00\xff"},
		{"POST", account + "/content/ai", false, 403, ""},
		{"GET", "/tenants/43/authorizers/wx_a/menu/live", false, 403, ""},
		{"GET", "/tenants/42/authorizers/wx_b/content/drafts", false, 403, ""},
		{"GET", "/tenants/42/access-keys", false, 403, ""},
		{"POST", "/tenants/42/projects", true, 403, ""},
		{"GET", account + "/content/../access-keys", false, 403, ""},
	} {
		req := httptest.NewRequest(tc.method, oa+prefix+tc.path, strings.NewReader("{}"))
		req.AddCookie(&http.Cookie{Name: oaCookie, Value: ref})
		req.Header.Set("Origin", oa)
		req.Header.Set("Authorization", "do-not-forward")
		req.Header.Set("X-AI-Run-ID", "run")
		req.Header.Set("Range", "bytes=0-1")
		if tc.write {
			req.Header.Set("X-Workspace-Request", "1")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != tc.status || tc.body != "" && w.Body.String() != tc.body || w.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if w.Code == 206 && w.Header().Get("Content-Range") != "bytes 0-1/20" {
			t.Error("range lost")
		}
		if w.Code == 200 && !w.Flushed {
			t.Error("AI response buffered")
		}
	}
}

func TestWritingChecksAccountBeforeModel(t *testing.T) {
	for _, tc := range []struct {
		permissions []string
		body        string
		allow       bool
	}{
		{nil, `{"platform":true}`, false},
		{[]string{"oa.content.manage"}, `{"operation":"write"}`, false},
		{[]string{"oa.content.manage"}, `{"operation":"write","platform":true}`, true},
		{[]string{"oa.content.manage"}, `{"operation":"compose"}`, true},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		if authorizeWriting(c, provider.Access{FuncIDs: []int{7}, Permissions: tc.permissions}) != tc.allow {
			t.Errorf("%s: %s", tc.body, w.Body)
		}
	}
}

func TestMiniLinkRoutes(t *testing.T) {
	for _, r := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/mini-links", true}, {"POST", "/mini-links/link", true}, {"POST", "/mini-links/unlink", true}, {"GET", "/mini-links/link", false}, {"POST", "/mini-links", false},
	} {
		if operationAllowed(provider.Operation{TenantID: "1", AppID: "oa", Path: "/tenants/1/authorizers/oa" + r.path, Method: r.method}) != r.want {
			t.Error(r)
		}
	}
}
