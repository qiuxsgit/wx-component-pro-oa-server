package openkey

import (
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-common/secretbox"
)

func TestOpenKeyLifecycle(t *testing.T) {
	ctx := context.Background()
	box, err := secretbox.New(strings.Repeat("00", 32))
	if err != nil {
		t.Fatal(err)
	}
	mem := &memoryKeys{}
	svc := New(mem, box, mem)
	client, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	in := Config{Name: "测试用途", OAuth: true, CallbackURL: "https://example.com/callback", ClientPublic: client.PublicKey().Bytes()}
	issued, err := svc.Create(ctx, "14", "wx1", "91", "fixture-binding", in)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := ecdh.P256().NewPublicKey(issued.ServerPublic)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := client.ECDH(peer)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hkdf.Key(sha256.New, shared, []byte(issued.AccessKey), "wxcp-access-secret-v1", 32)
	if err != nil {
		t.Fatal(err)
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)
	if got, err := box.Open(mem.value.secret); err != nil || got != secret || mem.value.secret == secret {
		t.Fatal("stored ciphertext does not match independently derived credentials")
	}
	const body = `{"state":"example"}`
	req := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(body))
	if err := accesskey.NewSigner(issued.AccessKey, secret).Sign(req, []byte(body)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(req, []byte(`{"state":"changed"}`)); !errors.Is(err, ErrClient) {
		t.Fatalf("modified body: %v", err)
	}
	if got, err := svc.Authenticate(req, []byte(body)); err != nil || got.AppID != "wx1" || !got.OAuth || got.JSSDK {
		t.Fatalf("authenticate = %+v, %v", got, err)
	}
	if _, err := svc.Authenticate(req, []byte(body)); !errors.Is(err, ErrClient) {
		t.Fatalf("replay: %v", err)
	}
	if err := svc.Revoke(ctx, "14", "wx2", "91", issued.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-account revoke: %v", err)
	}
	if err := svc.Revoke(ctx, "14", "wx1", "91", issued.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Active(ctx, issued.AccessKey); !errors.Is(err, ErrClient) {
		t.Fatalf("revoked key: %v", err)
	}
}

func TestOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Shop.Example:443/": "https://shop.example",
		"https://shop.example:8443": "https://shop.example:8443",
		"https://shop.example/path": "",
		"https://shop.example?":     "",
		"https://shop.example/#":    "",
		"https://shop.example:0443": "",
		"https://u@shop.example":    "",
		"http://shop.example":       "",
	} {
		if got := Origin(raw, true); got != want {
			t.Errorf("Origin(%s) = %q; want %q", raw, got, want)
		}
	}
}

type memoryKeys struct {
	value  Key
	nonces map[string]bool
}

func (m *memoryKeys) Insert(_ context.Context, key *Key, _ string) error {
	key.ID = "1"
	m.value = *key
	return nil
}
func (m *memoryKeys) Find(_ context.Context, key string) (Key, error) {
	if key != m.value.AccessKey {
		return Key{}, ErrNotFound
	}
	return m.value, nil
}
func (m *memoryKeys) List(context.Context, string, string) ([]Key, error) { return nil, nil }
func (m *memoryKeys) Revoke(_ context.Context, tid, appID, _ string, id string, at time.Time) error {
	if m.value.TenantID != tid || m.value.AppID != appID || m.value.ID != id {
		return ErrNotFound
	}
	m.value.RevokedAt = &at
	return nil
}
func (m *memoryKeys) ClaimNonce(_ context.Context, key string, _ time.Duration) (bool, error) {
	if m.nonces == nil {
		m.nonces = make(map[string]bool)
	}
	if m.nonces[key] {
		return false, nil
	}
	m.nonces[key] = true
	return true, nil
}
