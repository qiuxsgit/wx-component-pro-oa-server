package officialcontent

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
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

func TestFanUnionIDRecheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":200,"data":{"component_appid":"wxComponent","binding":"11","verified":true,"func_ids":[2],"open_account":{"state":"bound","binding_id":"2","open_appid":"wxOpen"}}}`))
	}))
	defer server.Close()
	client, err := provider.New(server.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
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
