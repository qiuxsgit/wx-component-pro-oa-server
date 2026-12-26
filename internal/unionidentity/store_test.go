package unionidentity

import (
	"errors"
	"os"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
)

func TestUnionIDSchema(t *testing.T) {
	for _, name := range []string{"init", "union-identity"} {
		data, err := os.ReadFile("../../sqls/" + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		sql := string(data)
		if !strings.Contains(sql, "CREATE TABLE IF NOT EXISTS oa_union_identity") || !strings.Contains(sql, "binding_id BIGINT NULL") || strings.Contains(sql, "INSERT INTO oa_union_identity") {
			t.Fatal("missing version or legacy backfill", name)
		}
	}
}

func TestUnionIDConflict(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	s := Store{DB: db, IDs: testdb.IDGen(t, db, "oa_union_identity")}
	sc := Scope{TenantID: 17, AppID: "wxFixture", Ownership: "11", BindingID: "9007199254740992", OpenAppID: "wxOpen"}
	t.Cleanup(func() { testdb.Exec(t, db, "DELETE FROM oa_union_identity WHERE appid=?", sc.AppID) })
	for i, uid := range []string{"A", "", "A", "B", "A"} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		conflict, err := s.Save(ctx, tx, Row{Scope: sc, OpenID: "O", UnionID: uid, Source: "oauth"})
		if err != nil || conflict != (i >= 3) {
			_ = tx.Rollback()
			t.Fatal(i, conflict, err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		got, err := s.Lookup(ctx, sc, "O")
		if i < 3 && (got != "A" || err != nil) || i >= 3 && (got != "" || !errors.Is(err, ErrConflict)) {
			t.Fatal(i, err)
		}
	}
	sc.BindingID = "9007199254740993"
	if got, err := s.Lookup(ctx, sc, "O"); err != nil || got != "" {
		t.Fatal("stale mapping", err)
	}
}

func TestUnionIDWhitespace(t *testing.T) {
	store := Store{}
	if _, err := store.Save(t.Context(), nil, Row{OpenID: "o", UnionID: " \t"}); err == nil {
		t.Fatal("accepted blank UnionID")
	}
}
