package officialcontent

import (
	"context"
	"slices"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
)

func TestMassSettingsContacts(t *testing.T) {
	db := testdb.Open(t)
	s := New(Deps{Jobs: NewRepository(db, testdb.IDGen(t, db, "official_mass_settings"))})
	scope := Scope{TenantID: 670123, AppID: "wxsettings", Recheck: func(context.Context) error { return nil }}
	ctx := provider.WithAccess(t.Context(), provider.Access{Binding: "assignment", Permissions: []string{"oa.content.manage"}})
	t.Cleanup(func() { testdb.Exec(t, db, "DELETE FROM official_mass_settings WHERE tenant_id=?", scope.TenantID) })
	contacts := []Contact{{Name: "one", Type: "OpenID", Value: "first"}}
	duplicate := append(slices.Clone(contacts), contacts[0])
	if _, err := s.ChangeSettings(ctx, scope, Settings{Contacts: &duplicate}); err == nil {
		t.Fatal("duplicate accepted")
	}
	saved, err := s.ChangeSettings(ctx, scope, Settings{Contacts: &contacts})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetRecipient(ctx, scope, "first"); err != nil {
		t.Fatal(err)
	}
	saved.AllowReprint = nil
	if _, err = s.ChangeSettings(ctx, scope, saved); err == nil {
		t.Fatal("old preview list restored withdrawn contact")
	}
	after, err := s.MassSettings(ctx, scope)
	if err != nil || after.Contacts == nil || len(*after.Contacts) != 0 {
		t.Fatal(after, err)
	}
}
