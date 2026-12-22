package userapi

import (
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/authorizer"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestFanScopePermissions(t *testing.T) {
	profile := &officialProfileProbe{profile: authorizer.Profile{AccountType: 1, AuthStatus: authorizer.AuthStatusAuthorized}}
	router := New(Deps{OfficialContent: officialcontent.New(officialcontent.Deps{Profiles: profile})})
	a := provider.Access{TenantID: 8, AppID: "wx", Binding: "1", UserID: 7}
	const base = "/tenants/8/authorizers/wx/content/fans/"
	for _, tc := range []struct{ right, method, path, body string }{
		{"oa.mass.send", "POST", "list", "{}"}, {"oa.fans.manage", "POST", "list", "{}"},
		{"oa.fans.manage", "POST", "change", `{"action":"add","openids":["a"]}`},
		{"oa.fans.view", "POST", "change", `{"action":"edit","openids":["a"]}`},
		{"oa.fans.view", "POST", "sync", "{}"}, {"oa.mass.send", "GET", "logs", ""},
		{"oa.content.manage", "GET", "tags", ""},
	} {
		a.Permissions = []string{tc.right}
		if got := request(t, router, a, tc.method, base+tc.path, tc.body, true); got.SubCode != 40301 {
			t.Fatalf("%+v returned %+v", tc, got)
		}
	}
	a.Permissions = []string{"oa.fans.view"}
	a.TenantID = 9
	if got := request(t, router, a, "POST", base+"list", "{}", true); got.SubCode != 40401 {
		t.Fatal(got)
	}
}
