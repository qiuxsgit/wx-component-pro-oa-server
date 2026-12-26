package weboauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestOAuthFlow(t *testing.T) {
	ctx := context.Background()
	keyA := openkey.Key{AccessKey: "ak_A", TenantID: "1", Binding: "fixture-binding", AppID: "wx1", OAuth: true, CallbackURL: "https://a.example/callback"}
	keyB := openkey.Key{AccessKey: "ak_B", TenantID: "1", Binding: "fixture-binding", AppID: "wx1", OAuth: true, CallbackURL: "https://b.example/callback"}
	p := &fakeProvider{auth: "https://auth.example"}
	store := &memoryState{records: make(map[string][]byte)}
	s := New(store, fakeKeys{keyA: keyA, keyB: keyB}, p, fakeIdentity{})
	in := AuthorizeInput{State: "business-state", Challenge: "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", Method: "S256"}
	open := func(key openkey.Key) StartResult {
		t.Helper()
		link, err := s.Authorize(ctx, key, in)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(link.URL)
		if err != nil || link.Expires != 60 || "https://"+u.Host != p.auth {
			t.Fatalf("bad launch: %+v", link)
		}
		if _, err := s.Start(ctx, u.Query().Get("ticket"), "other.example"); !errors.Is(err, ErrGrant) {
			t.Fatalf("wrong host %v", err)
		}
		start, err := s.Start(ctx, u.Query().Get("ticket"), u.Host)
		if err != nil || !strings.Contains(start.URL, "https://open.weixin.qq.com/connect/oauth2/authorize?") || !strings.Contains(start.URL, "component_appid=wx_component") {
			t.Fatalf("start: %+v %v", start, err)
		}
		if !strings.Contains(start.URL, "redirect_uri="+url.QueryEscape(p.auth+"/h5/oauth/callback")) {
			t.Fatal("wrong callback")
		}
		if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(start.State) {
			t.Fatal("WeChat state must use the documented ASCII alphanumeric subset")
		}
		if _, err := s.Start(ctx, u.Query().Get("ticket"), u.Host); !errors.Is(err, ErrGrant) {
			t.Fatalf("launch ticket was usable twice: %v", err)
		}
		return start
	}
	a := open(keyA)
	p.auth = "https://new.example"
	b := open(keyB)
	p.auth = ""
	if _, err := s.Authorize(ctx, keyA, in); !errors.Is(err, provider.ErrUnavailable) {
		t.Fatalf("missing auth origin: %v", err)
	}
	p.auth = "https://new.example"
	if a.State == b.State || a.Browser == b.Browser {
		t.Fatal("parallel attempts shared browser binding")
	}
	if _, err := s.Complete(ctx, CompleteInput{State: a.State, Code: "wechat-code"}, b.Browser); !errors.Is(err, ErrGrant) || p.exchanges != 0 {
		t.Fatalf("wrong browser used state: %v", err)
	}
	if _, err := s.Complete(ctx, CompleteInput{State: a.State, Code: "wechat-code", AppID: "wx_other"}, a.Browser); !errors.Is(err, ErrGrant) || p.exchanges != 0 {
		t.Fatalf("wrong appid used state: %v", err)
	}
	denial, err := s.Complete(ctx, CompleteInput{State: b.State}, b.Browser)
	if err != nil || denial != "https://b.example/callback?error=access_denied&state=business-state" {
		t.Fatalf("denial: %s, %v", denial, err)
	}
	result, err := s.Complete(ctx, CompleteInput{State: a.State, Code: "wechat-code"}, a.Browser)
	if err != nil || p.exchanges != 1 {
		t.Fatalf("complete: %v; exchanges=%d", err, p.exchanges)
	}
	businessURL, err := url.Parse(result)
	if err != nil || businessURL.Host != "a.example" || businessURL.Query().Get("state") != "business-state" {
		t.Fatalf("wrong callback: %s", result)
	}
	code := businessURL.Query().Get("code")
	if code == "" || code == "wechat-code" {
		t.Fatal("did not isolate the business code")
	}
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	for _, input := range [][2]string{{"", verifier}, {code, ""}, {"", ""}} {
		if _, err := s.Exchange(ctx, keyA, input[0], input[1]); !errors.Is(err, ErrRequest) {
			t.Errorf("missing exchange parameter: got %v, want ErrRequest", err)
		}
	}
	if _, err := s.Exchange(ctx, keyB, code, verifier); !errors.Is(err, ErrGrant) {
		t.Fatalf("cross-key exchange: %v", err)
	}
	if _, err := s.Exchange(ctx, keyA, code, strings.Repeat("a", 43)); !errors.Is(err, ErrGrant) {
		t.Fatalf("invalid PKCE: %v", err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			id, err := s.Exchange(ctx, keyA, code, verifier)
			if err == nil {
				if id.AppID != "wx1" || id.OpenID != "OpenID" || id.UnionID != nil {
					t.Errorf("bad snapshot: %+v", id)
				}
				wins.Add(1)
			} else if !errors.Is(err, ErrGrant) {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("successful exchanges = %d", wins.Load())
	}
}

type fakeProvider struct {
	snapshot  *provider.OpenAccount
	unionID   *string
	exchanges int
	auth      string
}

func (p *fakeProvider) ConsoleOrigins(context.Context) (provider.Origins, error) {
	return provider.Origins{Auth: p.auth}, nil
}

func (p *fakeProvider) Account(context.Context, string, string, string, string) (provider.Authorization, error) {
	return provider.Authorization{OpenAccount: p.snapshot, ComponentAppID: "wx_component", Binding: "fixture-binding"}, nil
}
func (f *fakeProvider) ExchangeOAuth(context.Context, string, string, string, string) (provider.Identity, error) {
	f.exchanges++
	return provider.Identity{OpenAccount: f.snapshot, OpenID: "OpenID", UnionID: f.unionID}, nil
}

type fakeIdentity struct{}

func (fakeIdentity) Save(context.Context, Identity) error { return nil }

type fakeKeys struct{ keyA, keyB openkey.Key }

func (k fakeKeys) Active(_ context.Context, id string) (openkey.Key, error) {
	if id == k.keyA.AccessKey {
		return k.keyA, nil
	}
	if id == k.keyB.AccessKey {
		return k.keyB, nil
	}
	return openkey.Key{}, openkey.ErrClient
}

type memoryState struct {
	mu      sync.Mutex
	records map[string][]byte
}

func (m *memoryState) Put(_ context.Context, key string, value []byte, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[key] = value
	return nil
}
func (m *memoryState) Read(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.records[key]
	if !ok {
		return nil, ErrGrant
	}
	return v, nil
}
func (m *memoryState) Consume(_ context.Context, key string, expected []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.records[key]
	if !ok || string(v) != string(expected) {
		return false, nil
	}
	delete(m.records, key)
	return true, nil
}

func TestProviderIdentityErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response string
		want     string
	}{
		{"inconsistent OpenID", `{"code":502,"subCode":50201}`, "server_error"},
		{"missing OpenID", `{"code":200,"data":{"openid":""}}`, "server_error"},
		{"WeChat unavailable", `{"code":502,"subCode":50200}`, "temporarily_unavailable"},
		{"authorization revoked", `{"code":403,"subCode":40301}`, "access_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.response))
			}))
			defer server.Close()
			client, err := provider.New(server.URL, "ak_test", "test-only")
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.ExchangeOAuth(t.Context(), "1", "wx1", "test-code", "fixture-binding")
			if err == nil {
				t.Fatal("invalid identity accepted")
			}
			p := pending{Callback: "https://a.example/callback", State: "test-state"}
			got, err := errorRedirect(p, err)
			if err != nil || got != p.Callback+"?error="+tc.want+"&state=test-state" {
				t.Fatalf("callback: %s, %v", got, err)
			}
		})
	}
}

func TestUnionIDGeneration(t *testing.T) {
	ctx := t.Context()
	k := openkey.Key{AccessKey: "ak", TenantID: "1", Binding: "fixture-binding", AppID: "wx1", OAuth: true, CallbackURL: "https://a.example/callback"}
	p := &fakeProvider{auth: "https://auth.example"}
	s := New(&memoryState{records: make(map[string][]byte)}, fakeKeys{keyA: k}, p, fakeIdentity{})
	verifier := strings.Repeat("a", 43)
	issue := func(rebind bool) *url.URL {
		t.Helper()
		link, err := s.Authorize(ctx, k, AuthorizeInput{State: "ok", Challenge: sha256Text(verifier), Method: "S256"})
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(link.URL)
		start, err := s.Start(ctx, u.Query().Get("ticket"), u.Host)
		if err != nil {
			t.Fatal(err)
		}
		if rebind {
			p.snapshot.BindingID = "4"
		}
		addr, err := s.Complete(ctx, CompleteInput{State: start.State, Code: "wc"}, start.Browser)
		if err != nil {
			t.Fatal(err)
		}
		u, _ = url.Parse(addr)
		return u
	}
	legacy := issue(false).Query().Get("code")
	p.snapshot = &provider.OpenAccount{State: "bound", BindingID: "1", OpenAppID: "wxOpen"}
	if _, err := s.Exchange(ctx, k, legacy, verifier); !errors.Is(err, ErrGrant) {
		t.Fatal("legacy grant accepted", err)
	}
	t.Run("bound whitespace UnionID", func(t *testing.T) {
		blank := " \t "
		p.unionID = &blank
		defer func() { p.unionID = nil }()
		code := issue(false).Query().Get("code")
		id, err := s.Exchange(ctx, k, code, verifier)
		if err != nil || id.OpenID != "OpenID" || id.UnionID != nil {
			t.Fatal("bound login with blank UnionID", err)
		}
	})
	code := issue(false).Query().Get("code")
	if code == "" {
		t.Fatal("missing grant")
	}
	p.snapshot.BindingID = "2"
	if _, err := s.Exchange(ctx, k, code, verifier); !errors.Is(err, ErrGrant) {
		t.Fatal("rebound grant accepted", err)
	}
	if issue(true).Query().Get("error") != "temporarily_unavailable" {
		t.Fatal("issued code for changed binding")
	}
	p.snapshot.State = "pending"
	if issue(false).Query().Get("error") != "temporarily_unavailable" {
		t.Fatal("issued code for pending binding")
	}
	p.snapshot = &provider.OpenAccount{State: "unbound", BindingID: "3"}
	if id, err := s.Exchange(ctx, k, issue(false).Query().Get("code"), verifier); err != nil || id.UnionID != nil {
		t.Fatal("unbound login", err)
	}
}
