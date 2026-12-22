package userapi

import (
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/authorizer"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestAnalyticsPermission(t *testing.T) {
	p := &officialProfileProbe{profile: authorizer.Profile{AppID: "wx", AccountType: 1, AuthStatus: authorizer.AuthStatusAuthorized}}
	router := New(Deps{OfficialContent: officialcontent.New(officialcontent.Deps{Profiles: p})})
	const base = "/tenants/1/authorizers/wx/content/analytics"
	a := provider.Access{TenantID: 1, AppID: "wx", Binding: "binding", UserID: 9, Permissions: []string{"oa.mass.send", "oa.publish"}}
	for method, endpoint := range map[string]string{"GET": "/report", "POST": "/sync"} {
		if got := request(t, router, a, method, base+endpoint, "", true); got.SubCode != 40301 {
			t.Fatal(got)
		}
	}
	a.Permissions = []string{"oa.analytics.view"}
	if got := request(t, router, a, "POST", base+"/sync", "", false); got.Code != 400 {
		t.Fatal(got)
	}
	a.Verified = true
	if got := request(t, router, a, "POST", base+"/sync", "", true); got.Code != 400 {
		t.Fatal(got)
	}
	a.FuncIDs = []int{7}
	a.Verified = false
	if got := request(t, router, a, "POST", base+"/sync", "", true); got.Code != 400 {
		t.Fatal(got)
	}
}
