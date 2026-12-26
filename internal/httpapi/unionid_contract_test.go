package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/weboauth"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

// The only stored identity belongs to generation 502.
type contractDB struct {
	driver.Connector
	driver.Conn
	hit bool
}

func (d *contractDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *contractDB) Close() error                                 { return nil }
func (d *contractDB) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	for i, want := range []any{"502", "o2", int64(7), "wxOA", "101", "wxA"} {
		if args[i].Value != want {
			return nil, errors.New("wrong identity scope")
		}
	}
	return &contractRows{hit: d.hit}, nil
}

type contractRows struct{ hit bool }

func (*contractRows) Columns() []string { return []string{"unionid", "conflict"} }
func (*contractRows) Close() error      { return nil }
func (r *contractRows) Next(v []driver.Value) error {
	if !r.hit {
		return io.EOF
	}
	r.hit = false
	v[0], v[1] = "u1", false
	return nil
}

func TestUnionIDContract(t *testing.T) {
	const body = `{"tenant_id":"7","appid":"wxOA","ownership_binding":"101","binding_id":"502","open_appid":"wxA","openid":"o2"}`
	const current = `,"open_account":{"state":"bound","binding_id":"502","open_appid":"wxA"}`
	for _, tc := range []struct{ name, snapshot, profile, want string }{
		{"hit", current, "", `{"status":"found","unionid":"u1"}`},
		{"unsubscribed", current, `{"subscribe":0}`, `{"status":"missing"}`},
		{"withoutUnionID", current, `{"subscribe":1,"openid":"o2"}`, `{"status":"missing"}`},
		{"oldProvider", "", "", `{"status":"changed"}`},
		{"unbound", `,"open_account":{"state":"unbound","binding_id":"501","open_appid":""}`, "", `{"status":"changed"}`},
		{"reboundB", `,"open_account":{"state":"bound","binding_id":"503","open_appid":"wxB"}`, "", `{"status":"changed"}`},
		{"backToA", `,"open_account":{"state":"bound","binding_id":"503","open_appid":"wxA"}`, "", `{"status":"changed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/user/info" {
					calls.Add(1)
					if tc.profile == "" || r.URL.Query().Get("openid") != "o2" {
						t.Error("unexpected WeChat lookup")
					}
					_, _ = io.WriteString(w, tc.profile)
					return
				}
				b, err := io.ReadAll(r.Body)
				sig, parseErr := accesskey.Parse(r.Header, time.Now())
				if err != nil || parseErr != nil || !sig.Verify(r, b, "test-only") || r.RequestURI != "/api/v1/internal/oa/account" || string(b) != `{"tenant_id":"7","appid":"wxOA","capability":"operations","binding":"101"}` {
					t.Error("invalid signed account check")
				}
				_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"wxComp","binding":"101","verified":true,"func_ids":[2]`+tc.snapshot+`}}`)
			}))
			defer server.Close()
			client, err := provider.New(server.URL, "ak_test", "test-only")
			if err != nil {
				t.Fatal(err)
			}
			db := sql.OpenDB(&contractDB{hit: tc.profile == ""})
			defer db.Close() //nolint:errcheck // Test fixture.
			content := officialcontent.New(officialcontent.Deps{Unions: &unionidentity.Store{DB: db}, Tokens: mcpReadTokens{}, Wx: wxopen.NewClient(wxopen.WithBaseURL(server.URL))})
			router := New(func(context.Context) error { return nil })
			RegisterInternal(router, "ak_test", "test-only", cache.NewLocal(), content, officialreply.Handler{}, client)
			const path = "/internal/oa/unionid"
			req := httptest.NewRequest("POST", path, strings.NewReader(body))
			if err := accesskey.NewSigner("ak_test", "test-only").Sign(req, []byte(body)); err != nil {
				t.Fatal(err)
			}
			replay := httptest.NewRequest("POST", path, strings.NewReader(body))
			replay.Header = req.Header.Clone()
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if tc.profile != "" && calls.Load() != 1 {
				t.Fatalf("WeChat calls = %d, want 1", calls.Load())
			}
			if w.Code != 200 || w.Body.String() != tc.want {
				t.Fatal(w.Code, w.Body)
			}
			w = httptest.NewRecorder()
			router.ServeHTTP(w, replay)
			if w.Code != 401 || w.Body.Len() != 0 {
				t.Fatal("replay accepted")
			}
		})
	}
}

type contractGrant struct {
	weboauth.StateStore
	raw []byte
}

func (g *contractGrant) Read(context.Context, string) ([]byte, error) { return g.raw, nil }
func (g *contractGrant) Consume(context.Context, string, []byte) (bool, error) {
	g.raw = nil
	return true, nil
}

type contractPlatform struct {
	weboauth.Platform
	snapshot *provider.OpenAccount
}

func (p *contractPlatform) Account(context.Context, string, string, string, string) (provider.Authorization, error) {
	return provider.Authorization{Binding: "101", OpenAccount: p.snapshot}, nil
}

func TestUnionIDContractOAuth(t *testing.T) {
	verifier := strings.Repeat("a", 43)
	hash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hash[:])
	key := openkey.Key{AccessKey: "ak", TenantID: "7", Binding: "101", AppID: "wxOA", OAuth: true, CallbackURL: "https://a.example/callback"}
	// Grant already issued under A, before the unbind.
	grant := &contractGrant{raw: []byte(`{"Pending":{"AccessKey":"ak","TenantID":"7","Binding":"101","AppID":"wxOA","Callback":"https://a.example/callback","Challenge":"` + challenge + `","OpenAccount":{"state":"bound","binding_id":"502","open_appid":"wxA"}},"Identity":{"appid":"wxOA","openid":"o2","unionid":null}}`)}
	platform := &contractPlatform{}
	svc := weboauth.New(grant, contractKeys{key}, platform, nil)
	code := strings.Repeat("c", 43)
	for _, snap := range []*provider.OpenAccount{nil, {State: "unbound", BindingID: "501"}, {State: "bound", BindingID: "503", OpenAppID: "wxB"}, {State: "bound", BindingID: "503", OpenAppID: "wxA"}} {
		platform.snapshot = snap
		if _, err := svc.Exchange(t.Context(), key, code, verifier); !errors.Is(err, weboauth.ErrGrant) {
			t.Fatal("accepted stale grant", err)
		}
	}
	platform.snapshot = &provider.OpenAccount{State: "bound", BindingID: "502", OpenAppID: "wxA"}
	id, err := svc.Exchange(t.Context(), key, code, verifier)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(id)
	if err != nil || string(raw) != `{"appid":"wxOA","openid":"o2","unionid":null}` {
		t.Fatal(string(raw), err)
	}
}

type contractKeys struct{ key openkey.Key }

func (k contractKeys) Active(context.Context, string) (openkey.Key, error) { return k.key, nil }
