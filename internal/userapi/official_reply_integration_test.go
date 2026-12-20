//go:build integration

package userapi

import (
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"github.com/gin-gonic/gin"
)

func TestOfficialReplyBindingAndVersion(t *testing.T) {
	db := testdb.Open(t)
	repo := officialreply.NewRepository(db, testdb.IDGen(t, db, "official_reply"))
	const app = "wxReplyTest"
	const base = "/tenants/940961/authorizers/" + app + "/auto-reply"
	t.Cleanup(func() { testdb.Exec(t, db, "DELETE FROM official_reply WHERE authorizer_appid=?", app) })
	var audit string
	router := New(Deps{OfficialReply: repo, Audit: func(_ *gin.Context, action string) { audit = action }})
	a := provider.Access{AppID: app, TenantID: 940961, Binding: "123", UserID: 42}
	check := func(method, suffix, body string, want int) string {
		t.Helper()
		res := request(t, router, a, method, base+suffix, body, true)
		if res.Code != want {
			t.Fatalf("%s %s want %d got %+v", method, suffix, want, res)
		}
		return string(res.Data)
	}
	check("GET", "", "", 200)
	check("PUT", "", "{}", 403)
	a.Permissions = []string{permReplyManage}
	if got := request(t, router, a, "PUT", base, "{}", false); got.Code != 400 {
		t.Fatal(got)
	}
	check("PUT", "", "{}", 400)
	const body = `{"version":0,"enabled":true,"rules":[{"name":"开门","enabled":true,"trigger":"exact","keywords":[" hello "],"reply":{"type":"text","content":"九点"}}]}`
	check("PUT", "", body, 200)
	if audit != "oa.reply.manage" {
		t.Fatal(audit)
	}
	check("PUT", "", body, 409)
	if !strings.Contains(check("GET", "", "", 200), "九点") {
		t.Fatal("missing saved rule")
	}
	if !strings.Contains(check("POST", "/match", `{"kind":"text","value":"Hello","version":1}`, 200), `"index":0`) {
		t.Fatal("preview")
	}
	for _, tc := range []struct {
		tid          int64
		app, binding string
		want         int
	}{
		{940961, app, "123", 1},
		{2, app, "123", 0},
		{940961, "wxreplytest", "123", 0},
		{940961, app, "456", 0},
	} {
		cfg, err := repo.Live(t.Context(), tc.tid, tc.app, tc.binding)
		if err != nil || len(cfg.Rules) != tc.want {
			t.Fatalf("%+v %v %v", tc, cfg, err)
		}
	}
	check("POST", "/match", `{"kind":"text","value":"hello","version":0}`, 409)
	off := strings.Replace(body, `"version":0,"enabled":true`, `"version":1,"enabled":false`, 1)
	check("PUT", "", off, 200)
	if cfg, err := repo.Live(t.Context(), 940961, app, "123"); err != nil || cfg.Enabled {
		t.Fatal("live after disable", cfg, err)
	}
	if cfg, err := repo.Get(t.Context(), 940961, app, "123"); err != nil || cfg.Version != 2 || cfg.Enabled || len(cfg.Rules) != 1 {
		t.Fatal("lost disabled rules", cfg, err)
	}
	a.Binding = "456"
	if got := check("GET", "", "", 200); strings.Contains(got, "九点") || !strings.Contains(got, `"version":0`) {
		t.Fatalf("previous rules after rebind: %s", got)
	}
	check("PUT", "", off, 409)
	check("PUT", "", strings.Replace(body, "九点", "十点", 1), 200)
	if cfg, err := repo.Live(t.Context(), 940961, app, "456"); err != nil || len(cfg.Rules) != 1 || cfg.Rules[0].Reply.Content != "十点" {
		t.Fatal(cfg, err)
	}
}
