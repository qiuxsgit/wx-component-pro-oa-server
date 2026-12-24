package userapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/authorizer"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
	"github.com/gin-gonic/gin"
)

type officialProfileProbe struct {
	profile authorizer.Profile
	calls   int
}

func (p *officialProfileProbe) GetProfile(context.Context, string) (*authorizer.Profile, error) {
	p.calls++
	return &p.profile, nil
}

type response struct {
	Code, SubCode int
	Data          json.RawMessage
}

func request(t *testing.T, router http.Handler, a provider.Access, method, path, body string, workspace bool) response {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(provider.WithAccess(t.Context(), a))
	if workspace {
		req.Header.Set("X-Workspace-Request", "1")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var res response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return res
}

func TestOfficialContentAccountScopeAndPermissions(t *testing.T) {
	p := &officialProfileProbe{profile: authorizer.Profile{AppID: "wxtest", AccountType: 1, AuthStatus: authorizer.AuthStatusAuthorized, FuncIDs: []int{11}}}
	svc := officialcontent.New(officialcontent.Deps{Profiles: p})
	router := New(Deps{OfficialContent: svc, OfficialReply: &officialreply.Repository{}})
	const base = "/tenants/1/authorizers/wxtest"
	const caps = base + "/content/capabilities"
	a := provider.Access{TenantID: 1, AppID: "wxtest", Binding: "1", UserID: 2}
	for _, tc := range []struct {
		access provider.Access
		path   string
		sub    int
	}{
		{provider.Access{}, caps, 40101},
		{a, strings.Replace(caps, "/1/", "/2/", 1), 40401},
		{a, strings.Replace(caps, "wxtest", "WxTest", 1), 40401},
		{provider.Access{TenantID: 1, AppID: "wxtest", UserID: 2}, caps, 40401},
	} {
		if got := request(t, router, tc.access, "GET", tc.path, "", true); got.SubCode != tc.sub || p.calls != 0 {
			t.Fatalf("got %+v calls=%d", got, p.calls)
		}
	}
	got := request(t, router, a, "GET", caps, "", true)
	if got.Code != 200 || !strings.Contains(string(got.Data), `"publish":{"available":false,"reason":"permission"}`) || !strings.Contains(string(got.Data), `"ai":{"available":false,"reason":"not_configured"}`) {
		t.Fatalf("capabilities %s", got.Data)
	}
	old := httptest.NewRecorder()
	router.ServeHTTP(old, httptest.NewRequest("POST", base+"/content/platform-drafts/3/publish", nil))
	if old.Code != 404 {
		t.Fatal("platform publish route must be removed", old.Code)
	}
	for _, path := range []string{"/draft-assets/prepare", "/draft-assets"} {
		if got := request(t, router, a, "POST", base+"/content"+path, "{}", true); got.Code != 403 {
			t.Fatalf("upload permission %s %+v", path, got)
		}
	}
	a.AIAvailable = true
	if got := request(t, router, a, "GET", caps, "", true); !strings.Contains(string(got.Data), `"ai":{"available":true}`) {
		t.Fatalf("capabilities %s", got.Data)
	}
	for _, endpoint := range []string{"/drafts", "/publish-jobs", "/platform-drafts", "/mass-preview", "/publish-audience", "/mass-settings", "/published/delete"} {
		if got := request(t, router, a, "POST", base+"/content"+endpoint, "{}", true); got.SubCode != 40301 {
			t.Fatalf("%s %+v", endpoint, got)
		}
	}
	if got := request(t, router, a, "PUT", base+"/auto-reply", "{}", true); got.SubCode != 40301 {
		t.Fatal(got)
	}
	a.Permissions = []string{permContentManage}
	if got := request(t, router, a, "POST", base+"/content/drafts", "{}", false); got.Code != 400 {
		t.Fatal(got)
	}
	if got := request(t, router, a, "POST", base+"/content/drafts", "{}", true); got.Code != 400 {
		t.Fatal(got)
	}
	if got := request(t, router, a, "POST", base+"/content/publish-jobs", "{}", true); got.Code != 403 {
		t.Fatal(got)
	}
	p.profile.AccountType = 2
	if got := request(t, router, a, "GET", caps, "", true); got.Code != 403 {
		t.Fatal(got)
	}
}

func TestOfficialMenuScope(t *testing.T) {
	p := &officialProfileProbe{profile: authorizer.Profile{AppID: "wxtest", AccountType: 1}}
	svc := officialcontent.New(officialcontent.Deps{Profiles: p, Cache: cache.NewLocal()})
	var lastAction string
	var result int
	router := New(Deps{OfficialContent: svc, OfficialMenu: officialmenu.New(nil, nil, svc), Audit: func(c *gin.Context, action string) { lastAction = action; result, _, _ = httpx.Result(c) }})
	const base = "/tenants/1/authorizers/wxtest/menu/"
	a := provider.Access{TenantID: 1, AppID: "wxtest", Binding: "1", UserID: 2}
	for _, key := range []string{permMenuManage, permMenuPublish, ""} {
		a.Permissions = []string{key}
		for _, path := range []string{"save", "discard", "import", "publish", "remove", "resolve", "match"} {
			want := 403
			if key == permMenuManage && (path == "save" || path == "discard" || path == "import") || key == permMenuPublish && (path == "publish" || path == "remove" || path == "resolve") || key != "" && path == "match" {
				want = 400
			}
			got := request(t, router, a, "POST", base+path, "{", true)
			if got.Code != want || result != want || lastAction != "oa.menu."+path {
				t.Errorf("%s %s %+v, audit %s %d", key, path, got, lastAction, result)
			}
		}
		before := p.calls
		got := request(t, router, a, "GET", base+"tags", "", true)
		if (p.calls != before) != (key != "") || got.Code != 403 {
			t.Errorf("menu tag access %s %+v", key, got)
		}
	}
	// The user loses the permission while waiting for the lock.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/oa/session" {
			t.Errorf("unexpected call %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"code":200,"data":{"operator_id":"2","binding":"1","permissions":[]}}`)
	}))
	t.Cleanup(upstream.Close)
	client, err := provider.New(upstream.URL, "ak_test", "secret")
	if err != nil {
		t.Fatal(err)
	}
	a.Client, a.Session, a.Permissions = client, "sid", []string{permMenuManage}
	if got := request(t, router, a, "POST", base+"save", "{}", true); got.SubCode != 40301 {
		t.Fatalf("permission revoked before lock: %+v", got)
	}
}

func TestWeChatIPDenied(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"code":502,"subCode":50202,"message":"private backend details"}`)
	}))
	defer server.Close()
	client, err := provider.New(server.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Token(t.Context(), "1", "wx_a", "binding")
	for _, report := range []func(*gin.Context, error){contentError, menuError} {
		for _, cause := range []error{err, &wxopen.APIError{ErrCode: 61004, ErrMsg: "private upstream details"}} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/", nil)
			report(c, cause)
			if !strings.Contains(w.Body.String(), "IP 白名单") || strings.Contains(w.Body.String(), "private") {
				t.Errorf("unexpected error: %s", w.Body)
			}
		}
	}
}

func TestSingleArticleRoutesRequireManagementAndRejectGroupWrites(t *testing.T) {
	p := &officialProfileProbe{profile: authorizer.Profile{AppID: "wxtest", AccountType: 1, AuthStatus: authorizer.AuthStatusAuthorized}}
	router := New(Deps{OfficialContent: officialcontent.New(officialcontent.Deps{Profiles: p})})
	const root = "/tenants/1/authorizers/wxtest/content/platform-drafts"
	a := provider.Access{TenantID: 1, AppID: "wxtest", Binding: "1", UserID: 2}
	for _, tc := range []struct{ method, path string }{{"POST", "/3/articles"}, {"PATCH", "/3/articles/x"}, {"DELETE", "/3/articles/x"}} {
		if got := request(t, router, a, tc.method, root+tc.path, "{}", true); got.Code != 403 {
			t.Fatal(tc, got)
		}
	}
	a.Permissions = []string{permContentManage}
	if got := request(t, router, a, "POST", root+"/3/push", `{"revision":"1","mcp_push":"unverified"}`, true); got.Code != 403 {
		t.Fatal(got)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "", "{}"},
		{"POST", "", `{"article":{},"articles":[]}`},
		{"POST", "/3/articles", `{"article":{"id":"other"},"revision":"1"}`},
		{"PATCH", "/3", `{"articles":{}}`},
		{"PATCH", "/3/articles/x", `{"article_revision":"a","article":{"title":"ok"},"articles":[]}`},
		{"PATCH", "/3/articles/x", `{"article_revision":"a","article":{"id":"y"}}`},
		{"PATCH", "/3/articles/x", `{"article_revision":"a","article":{}} {"articles":[]}`},
		{"DELETE", "/3/articles/x?revision=1", `{"articles":[]}`},
	} {
		if got := request(t, router, a, tc.method, root+tc.path, tc.body, true); got.Code != 400 {
			t.Fatal(tc, got)
		}
	}
}
