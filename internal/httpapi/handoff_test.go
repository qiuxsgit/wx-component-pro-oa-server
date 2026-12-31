package httpapi

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func (p *handoffPlatform) ConsoleOrigins(context.Context) (provider.Origins, error) {
	return provider.Origins{Console: p.origins.Console, OA: p.origins.OA, Auth: p.auth}, p.originsErr
}

type handoffPlatform struct {
	originsErr error
	auth       string
	origins    Origins
	testSessions
	page      string
	challenge string
	calls     int
}

func (p *handoffPlatform) Redeem(_ context.Context, in provider.Handoff) (provider.Reference, error) {
	p.calls++
	app := "wx_a"
	if p.page == "workspace/topics" {
		app = ""
	}
	if in.TenantID != "42" || in.AppID != app || in.Page != p.page || fmt.Sprintf("%x", sha256.Sum256([]byte(in.Verifier))) != p.challenge {
		return provider.Reference{}, provider.ErrForbidden
	}
	return provider.Reference{Session: strings.Repeat("f", 64), MaxAge: 3600}, nil
}
func TestHandoff(t *testing.T) {
	const console = "https://console.example.com"
	const oa = "https://oa.example.com"
	p := new(handoffPlatform)
	r := New(func(context.Context) error { return nil })
	origins, err := NewOrigins(console, oa)
	if err != nil {
		t.Fatal(err)
	}
	p.origins = origins
	p.page = "docs"
	query := ""
	RegisterConsole(r, p)
	start := func() (*http.Cookie, url.Values) {
		req := httptest.NewRequest("GET", oa+"/api/oa/v1/handoff/start?tid=42&appid=wx_a&page="+url.QueryEscape(p.page), nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		loc, err := w.Result().Location()
		if w.Code != 303 || err != nil || loc.Query().Get("page") != p.page || loc.Scheme+"://"+loc.Host+loc.Path != console+"/oa-entry" || len(w.Result().Cookies()) != 1 {
			t.Fatalf("start %d", w.Code)
		}
		cookie := w.Result().Cookies()[0]
		if !cookie.HttpOnly || !cookie.Secure || cookie.Domain != "" || !strings.HasPrefix(cookie.Name, "__Host-") || strings.Contains(loc.String(), cookie.Value) {
			t.Fatal("browser binding exposed")
		}
		return cookie, loc.Query()
	}
	a, q := start()
	b, _ := start()
	if a.Name == b.Name {
		t.Fatal("tabs share state")
	}
	p.challenge = q.Get("challenge")
	complete := func(from string, ck *http.Cookie, want int) *httptest.ResponseRecorder {
		v := url.Values{"state": {q.Get("state")}, "code": {strings.Repeat("a", 64)}}
		if query != "" {
			v.Set("query", query)
		}
		req := httptest.NewRequest("POST", oa+"/api/oa/v1/handoff/complete", strings.NewReader(v.Encode()))
		req.AddCookie(ck)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", from)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("complete %d want %d", w.Code, want)
		}
		return w
	}
	complete("https://other.example.com", a, 403)
	complete(console, b, 400)
	if p.calls != 0 {
		t.Fatal("invalid callback reached provider")
	}
	w := complete(console, a, 303)
	if w.Header().Get("Location") != "/tenants/42/authorizers/wx_a/docs?oa_handoff=1" || p.calls != 1 {
		t.Fatal("wrong target")
	}
	var ref *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == "__Host-wxcp_oa_session" {
			ref = ck
		}
	}
	if ref == nil || ref.Domain != "" || !ref.HttpOnly || !ref.Secure || ref.MaxAge != 3600 {
		t.Fatal("wrong cookie")
	}
	for _, tc := range []struct {
		cookie *http.Cookie
		want   int
	}{{ref, 200}, {&http.Cookie{Name: "wxcp_user_session", Value: "console"}, 401}} {
		req := httptest.NewRequest("GET", oa+"/api/oa/v1/tenants/42/authorizers/wx_a/context", nil)
		req.AddCookie(tc.cookie)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("operator %d", w.Code)
		}
	}
	for _, page := range []string{"content/drafts", "content/wechat-drafts", "content/materials", "content/records", "content/settings"} {
		p.page = page
		a, q = start()
		p.challenge = q.Get("challenge")
		want := "/tenants/42/authorizers/wx_a/" + p.page + "?oa_handoff=1"
		query = ""
		if p.page == "content/records" {
			query = "?job=123"
			want += "&job=123"
		}
		if got := complete(console, a, 303).Header().Get("Location"); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}
func TestHandoffOrigins(t *testing.T) {
	if _, err := NewOrigins("", ""); err == nil {
		t.Error("accepted missing origins")
	}
	for _, other := range []string{"", "https://a.example.com", "https://b.example.net", "http://b.example.com", "https://b.example.com/"} {
		if _, err := NewOrigins("https://a.example.com", other); err == nil {
			t.Fatalf("accepted %q", other)
		}
	}
}

func TestLiveOrigins(t *testing.T) {
	p := new(handoffPlatform)
	r := New(func(context.Context) error { return nil })
	p.origins = Origins{Console: "https://console.example.com", OA: "https://oa.example.com"}
	RegisterConsole(r, p)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "https://oa.example.com/api/oa/v1/handoff/console?tid=42&appid=wx_a", nil))
	if w.Code != 302 || w.Header().Get("Location") != "https://console.example.com/tenants/42/authorizers/wx_a" {
		t.Fatalf("return: %d %s", w.Code, w.Header().Get("Location"))
	}
}

func (p *handoffPlatform) Site(context.Context) (provider.Site, error) {
	return provider.Site{PlatformName: "示例", IconURL: "https://example.com/icon.png"}, nil
}

func TestConsoleSite(t *testing.T) {
	p := &handoffPlatform{origins: Origins{Console: "https://console.example.com", OA: "https://oa.example.com"}}
	r := New(func(context.Context) error { return nil })
	RegisterConsole(r, p)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", p.origins.OA+"/api/oa/v1/site", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"icon_url":"https://example.com/icon.png"`) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("site: %d %s", w.Code, w.Body.String())
	}
}

func TestWorkspaceLinks(t *testing.T) {
	p := &handoffPlatform{origins: Origins{Console: "https://console.example.com", OA: "https://oa.example.com"}}
	r := New(func(context.Context) error { return nil })
	RegisterConsole(r, p)
	for page, path := range map[string]string{"tokens": "settings/profile?tab=tokens", "profile": "settings/profile", "notifications": "notifications", "logout": "workbench?logout=1", "unknown": "authorizers/wx_a", "dispatch": "authorizers/wx_a/dispatch"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", p.origins.OA+"/api/oa/v1/handoff/console?tid=42&appid=wx_a&page="+page, nil))
		if w.Header().Get("Location") != p.origins.Console+"/tenants/42/"+path {
			t.Errorf("unexpected destination for %s", page)
		}
	}
}

func TestConsoleChangesWithoutRestart(t *testing.T) {
	p := &handoffPlatform{origins: Origins{Console: "https://console.example.com", OA: "https://oa.example.com"}}
	r := New(func(context.Context) error { return nil })
	p.auth = "https://auth.example.com"
	RegisterConsole(r, p)
	get := func(host string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://"+host+"/api/oa/v1/handoff/start?tid=42&appid=wx_a&page=docs", nil))
		if w.Code != want || want == 303 && !strings.HasPrefix(w.Header().Get("Location"), p.origins.Console+"/oa-entry?") {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	get("oa.example.com", 303)
	p.origins = Origins{Console: "https://new.example.com", OA: "https://next.example.com"}
	get("oa.example.com", 403)
	get("next.example.com", 303)
	p.auth = p.origins.OA
	get("next.example.com", 503)
	p.auth = ""
	get("next.example.com", 303)
	p.originsErr = provider.ErrUnavailable
	get("next.example.com", 503)
	p.originsErr = nil
	p.origins.OA = ""
	get("next.example.com", 503)
}

func TestOperationTargets(t *testing.T) {
	for _, page := range []string{"content", "content/other", "https://example.com"} {
		if validTarget("42", "wx_a", page) {
			t.Errorf("accepted %s", page)
		}
	}
	for _, page := range []string{"editor", "menu", "auto-reply", "fans", "analytics"} {
		if !validTarget("42", "wx_a", page) {
			t.Errorf("missing %s", page)
		}
	}
	for _, tc := range []struct {
		page, query string
		ok          bool
	}{
		{"content/records", "?job=123", true},
		{"content/records", "?job=0", false},
		{"content/records", "?job=1&job=2", false},
		{"content/records", "?view=records&job=123", false},
		{"content/drafts", "?job=123", false},
		{"content/materials", "?view=settings", false},
		{"editor", "?draft_id=9223372036854775807", true},
		{"editor", "?media_id=abc-1_Z", true},
		{"editor", "?draft_id=1&media_id=foo", false},
		{"editor", "?draft_id=9223372036854775808", false},
		{"editor", "?next=https://example.com", false},
		{"docs", "?oa_handoff=1", false},
	} {
		if _, ok := operationQuery(tc.page, tc.query); ok != tc.ok {
			t.Errorf("wrong query result %q", tc.query)
		}
	}
}

func TestMCPPushHandoff(t *testing.T) {
	for raw, want := range map[string]bool{"?draft_id=35&mcp_revision=2&mcp_push=abc123": true, "?draft_id=35&mcp_push=a": false, "?draft_id=35&mcp_push=a%2Fb&mcp_revision=1": false} {
		if _, ok := operationQuery("editor", raw); ok != want {
			t.Errorf("%s %v", raw, ok)
		}
	}
}

func TestWorkspaceHandoff(t *testing.T) {
	const oa = "https://oa.example.com/api/oa/v1"
	p := &handoffPlatform{origins: Origins{Console: "https://console.example.com", OA: "https://oa.example.com"}, page: "workspace/topics"}
	r := New(func(context.Context) error { return nil })
	RegisterConsole(r, p)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", oa+path, nil)
		req.AddCookie(&http.Cookie{Name: oaCookie, Value: strings.Repeat("c", 64)})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, query := range []string{"page=workspace&appid=wx", "page=workspace&appid=", "page=editor", "page=workspace/foo"} {
		if w := get("/handoff/start?tid=42&" + query); w.Code != 400 {
			t.Errorf("%s accepted", query)
		}
	}
	if w := get("/tenants/42/authorizers//context"); w.Code != 400 {
		t.Fatal("empty appid accepted")
	}
	w := get("/handoff/start?tid=42&page=workspace%2Ftopics")
	if w.Code != 303 {
		t.Fatalf("start %d", w.Code)
	}
	loc, _ := w.Result().Location()
	if loc.Query().Has("appid") {
		t.Fatal("unexpected appid")
	}
	p.challenge = loc.Query().Get("challenge")
	req := httptest.NewRequest("POST", oa+"/handoff/complete", strings.NewReader("state="+loc.Query().Get("state")+"&code="+strings.Repeat("a", 64)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", p.origins.Console)
	req.AddCookie(w.Result().Cookies()[0])
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 303 || w.Header().Get("Location") != "/tenants/42/workspace/topics?oa_handoff=1" {
		t.Fatalf("complete %d %s", w.Code, w.Header().Get("Location"))
	}
	if w = get("/tenants/42/workspace/context"); w.Code != 200 || !strings.Contains(w.Body.String(), `"role":"user"`) || strings.Contains(w.Body.String(), "binding") {
		t.Fatalf("workspace %d %s", w.Code, w.Body.String())
	}
	p.err = provider.ErrForbidden
	if w = get("/tenants/42/workspace/context"); w.Code != 403 {
		t.Fatal("revocation ignored")
	}
}

func TestMiniLinkHandoff(t *testing.T) {
	if !validTarget("1", "wx1", "mini-links") || validTarget("1", "", "mini-links") {
		t.Fatal("mini-links requires an account")
	}
}
