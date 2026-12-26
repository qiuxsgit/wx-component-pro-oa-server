package officialcontent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestFanUnionIDGeneration(t *testing.T) {
	db := testdb.Open(t)
	ids := testdb.IDGen(t, db, "oa_union_identity", "official_fan")
	s := New(Deps{Jobs: NewRepository(db, ids), Unions: &unionidentity.Store{DB: db, IDs: ids}})
	scope := Scope{TenantID: 92227, AppID: "wxFanUnionTest"}
	a := provider.Access{Binding: "11"}
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_fan WHERE appid=?", scope.AppID)
		testdb.Exec(t, db, "DELETE FROM oa_union_identity WHERE appid=?", scope.AppID)
	})
	check := func(want int) {
		t.Helper()
		page, err := s.Fans(provider.WithAccess(t.Context(), a), scope, FanFilter{Word: "UnionFixture"})
		if err != nil || page.Total != want {
			t.Fatal("unexpected search result", page.Total, err)
		}
	}
	f := Fan{ID: "882781", OpenID: "o", UnionID: "UnionFixture"}
	save := func() {
		t.Helper()
		ctx := provider.WithAccess(t.Context(), a)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback() //nolint:errcheck // No-op after commit.
		if _, err = s.collectFan(ctx, tx, scope, f.OpenID, f.UnionID); err != nil {
			t.Fatal(err)
		}
		if err = saveFanProfiles(ctx, tx, scope, []Fan{f}); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	save()
	check(1)
	a.OpenAccount = &provider.OpenAccount{State: "bound", BindingID: "9282", OpenAppID: "wxOpen"}
	check(0)
	save()
	check(1)
	a.OpenAccount.State = "pending"
	check(0)
	a.OpenAccount.State = "bound"
	a.OpenAccount.BindingID = "9283"
	check(0)
	save()
	check(1)
	f.UnionID = "OtherUnionFixture"
	save()
	check(0)
}

func fanUnionClient(t *testing.T) *provider.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		sig, err := accesskey.Parse(r.Header, time.Now())
		if r.URL.Path != "/api/v1/internal/oa/account" || readErr != nil || err != nil || !sig.Verify(r, body, "test-only") {
			t.Error("invalid account request signature")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"code":200,"data":{"component_appid":"wxComponent","binding":"11","verified":true,"func_ids":[2],"open_account":{"state":"bound","binding_id":"2","open_appid":"wxOpen"}}}`))
	}))
	t.Cleanup(server.Close)
	client, err := provider.New(server.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestFanUnionIDRecheck(t *testing.T) {
	client := fanUnionClient(t)
	scope := Scope{TenantID: 17, AppID: "wx1"}
	a, err := client.AccountAccess(t.Context(), scope.TenantID, scope.AppID, "11")
	if err != nil || !a.OpenAccount.Bound() {
		t.Fatal("no binding", err)
	}
	ctx := provider.WithAccess(t.Context(), a)
	if err = recheckFanAccount(ctx, scope); err != nil {
		t.Fatal(err)
	}
	a.OpenAccount.BindingID = "1"
	if err = recheckFanAccount(ctx, scope); err == nil {
		t.Fatal("accepted profile after rebind")
	}
}

// Both list reads and WeChat return the same profile. Only the identity
// store should query its existing mapping, without rewriting the fan.
func TestFanUnionIDUnchangedSync(t *testing.T) {
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/user/get":
			_, _ = io.WriteString(w, `{"total":1,"count":1,"data":{"openid":["o"]}}`)
		case "/cgi-bin/user/info/batchget":
			_, _ = io.WriteString(w, `{"user_info_list":[{"openid":"o","subscribe":1,"unionid":"U","subscribe_time":42,"tagid_list":[]}]}`)
		case "/cgi-bin/tags/get":
			_, _ = io.WriteString(w, `{"tags":[]}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer wx.Close()
	scope := Scope{TenantID: 17, AppID: "wx1"}
	access, err := fanUnionClient(t).AccountAccess(t.Context(), scope.TenantID, scope.AppID, "11")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &unchangedFanDB{}
	db := sql.OpenDB(fixture)
	defer db.Close() //nolint:errcheck // Test fixture.
	svc := New(Deps{Wx: wxopen.NewClient(wxopen.WithBaseURL(wx.URL)), Tokens: publishTestAccount{}, Jobs: NewRepository(db, nil), Unions: &unionidentity.Store{DB: db}})
	detail, err := svc.syncFans(provider.WithAccess(t.Context(), access), scope)
	if err != nil || detail != "" || !fixture.collected {
		t.Fatal("unchanged profile was not collected", detail, err)
	}
}

type unchangedFanDB struct{ collected bool }

func (d *unchangedFanDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (*unchangedFanDB) Driver() driver.Driver                          { return nil }
func (*unchangedFanDB) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("unexpected fan write")
}
func (*unchangedFanDB) Close() error                { return nil }
func (d *unchangedFanDB) Begin() (driver.Tx, error) { return d, nil }
func (*unchangedFanDB) Commit() error               { return nil }
func (*unchangedFanDB) Rollback() error             { return nil }
func (d *unchangedFanDB) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(q, "FROM official_fan_log"):
		return &fanFixtureRows{values: []driver.Value{int64(0)}}, nil
	case strings.Contains(q, "FROM official_fan_tag"):
		return &fanFixtureRows{}, nil
	case strings.HasPrefix(q, "SELECT id,openid,"):
		return &fanFixtureRows{values: []driver.Value{"1", "o", "U", "", "", "", int64(42)}}, nil
	case strings.HasPrefix(q, "SELECT unionid,conflict FROM oa_union_identity"):
		d.collected = args[0].Value == "2" && args[1].Value == "o"
		return &fanFixtureRows{values: []driver.Value{"U", false}}, nil
	default:
		return nil, fmt.Errorf("unexpected query %s", q)
	}
}

type fanFixtureRows struct{ values []driver.Value }

func (r *fanFixtureRows) Columns() []string { return make([]string, len(r.values)) }
func (*fanFixtureRows) Close() error        { return nil }
func (r *fanFixtureRows) Next(dest []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.values = nil
	return nil
}
