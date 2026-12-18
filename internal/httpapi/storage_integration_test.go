//go:build integration

package httpapi_test

import (
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"

	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
	"gitee.com/qiuxsgit/wx-component-pro-common/secretbox"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/jssdk"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/weboauth"
)

func TestOAStorage(t *testing.T) {
	dsn, addr := os.Getenv("OA_TEST_MYSQL_DSN"), os.Getenv("OA_TEST_REDIS_ADDR")
	if dsn == "" || addr == "" {
		t.Skip("configure disposable OA_TEST_MYSQL_DSN and OA_TEST_REDIS_ADDR")
	}
	ctx := t.Context()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	r := openkey.RedisCounter{Client: rdb}
	ids := idgen.NewWithPrefix(r, "wxcp:oa:idseq:", 1, 1)
	app := "wx" + rand.Text()[:20]
	t.Run("binary identity keys and UnionID", func(t *testing.T) {
		repo := weboauth.IdentitySQL{DB: db, IDs: ids}
		union, conflict := "U1", "U2"
		for _, id := range []weboauth.Identity{{AppID: app, OpenID: "X"}, {AppID: app, OpenID: "x"}, {AppID: app, OpenID: "X", UnionID: &union}, {AppID: app, OpenID: "X"}} {
			if err := repo.Save(ctx, id); err != nil {
				t.Fatal(err)
			}
		}
		if err := repo.Save(ctx, weboauth.Identity{AppID: app, OpenID: "X", UnionID: &conflict}); err == nil {
			t.Fatal("conflicting UnionID accepted")
		}
		var got string
		var rows int
		if err := db.QueryRowContext(ctx, `SELECT unionid FROM oa_wechat_identity WHERE appid=? AND openid='X'`, app).Scan(&got); err != nil || got != union {
			t.Fatalf("UnionID: %q %v", got, err)
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM oa_wechat_identity WHERE appid=?`, app).Scan(&rows); err != nil || rows != 2 {
			t.Fatalf("count: %d %v", rows, err)
		}
	})
	t.Run("access key ciphertext and scoped revocation", func(t *testing.T) {
		box, err := secretbox.New(strings.Repeat("00", 32))
		if err != nil {
			t.Fatal(err)
		}
		keys := openkey.New(openkey.SQLStore{DB: db, IDs: ids}, box, r)
		peer, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		issued, err := keys.Create(ctx, "1", app, "2", "fixture-binding", openkey.Config{Name: "local test", JSSDK: true, Origins: []string{"https://shop.example"}, ClientPublic: peer.PublicKey().Bytes()})
		if err != nil {
			t.Fatal(err)
		}
		var encrypted string
		if err := db.QueryRowContext(ctx, `SELECT secret_enc FROM oa_access_key WHERE access_key=?`, issued.AccessKey).Scan(&encrypted); err != nil {
			t.Fatal(err)
		}
		pub, err := ecdh.P256().NewPublicKey(issued.ServerPublic)
		if err != nil {
			t.Fatal(err)
		}
		shared, err := peer.ECDH(pub)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := hkdf.Key(sha256.New, shared, []byte(issued.AccessKey), "wxcp-access-secret-v1", 32)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := box.Open(encrypted); err != nil || got != base64.RawURLEncoding.EncodeToString(raw) || encrypted == got {
			t.Fatal("stored ciphertext failed independent agreement")
		}
		if err := keys.Revoke(ctx, "2", app, "2", issued.ID); !errors.Is(err, openkey.ErrNotFound) {
			t.Fatalf("wrong scope: %v", err)
		}
		if err := keys.Revoke(ctx, "1", app, "2", issued.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := keys.Active(ctx, issued.AccessKey); !errors.Is(err, openkey.ErrClient) {
			t.Fatalf("key did not revoke: %v", err)
		}
	})
	t.Run("Redis compare and consume", func(t *testing.T) {
		s := weboauth.RedisStore{Client: rdb}
		k := "test:" + app
		want := []byte(`{"state":"match"}`)
		if err := s.Put(ctx, k, want, time.Minute); err != nil {
			t.Fatal(err)
		}
		if won, err := s.Consume(ctx, k, []byte("wrong")); err != nil || won {
			t.Fatalf("wrong record consumed: %t %v", won, err)
		}
		var wins atomic.Int32
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				won, err := s.Consume(ctx, k, want)
				if err != nil {
					t.Error(err)
				}
				if won {
					wins.Add(1)
				}
			})
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("consume successes: %d", wins.Load())
		}
	})
	t.Run("concurrent ticket refresh and revocation", func(t *testing.T) {
		var fetches atomic.Int32
		p := &testPlatform{}
		k := openkey.Key{AppID: app, TenantID: "1", Binding: "fixture-binding", JSSDK: true, AccessKey: "ak_test", Origins: []string{"https://a.example", "https://b.example"}}
		s := jssdk.Service{Platform: p, Tickets: jssdk.RedisTickets{Client: rdb}, Keys: testActive{k}, Fetch: func(context.Context, string) (string, time.Duration, error) {
			fetches.Add(1)
			time.Sleep(25 * time.Millisecond)
			return "fake-ticket", time.Minute, nil
		}}
		var wg sync.WaitGroup
		for i := range 12 {
			wg.Go(func() {
				got, err := s.Sign(ctx, k, k.Origins[i%2]+"/page?x=%2f&y=1")
				if err != nil || got.AppID != app || len(got.Signature) != 40 {
					t.Errorf("sign = %+v, %v", got, err)
				}
			})
		}
		wg.Wait()
		if fetches.Load() != 1 {
			t.Fatalf("ticket fetched %d times", fetches.Load())
		}
		if _, err := s.Sign(ctx, k, "https://child.a.example/page"); !errors.Is(err, provider.ErrForbidden) {
			t.Fatalf("unexpected subdomain authorization: %v", err)
		}
		p.revoked = true
		if _, err := s.Sign(ctx, k, "https://b.example/page"); !errors.Is(err, provider.ErrForbidden) {
			t.Fatalf("stale ticket authorized signing: %v", err)
		}
	})
}

type testPlatform struct{ revoked bool }

func (p *testPlatform) Account(context.Context, string, string, string, string) (provider.Authorization, error) {
	if p.revoked {
		return provider.Authorization{}, provider.ErrForbidden
	}
	return provider.Authorization{ComponentAppID: "wx_component", Binding: "fixture-binding"}, nil
}
func (*testPlatform) Token(context.Context, string, string, string) (string, error) {
	return "test-token", nil
}

type testActive struct{ key openkey.Key }

func (t testActive) Active(context.Context, string) (openkey.Key, error) { return t.key, nil }
