package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/filestorage"
	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestMCPActionsRequireSeparateApprovalAndPermission(t *testing.T) {
	a := provider.Access{TenantID: 1, AppID: "wx", UserID: 2, Binding: "5", Permissions: []string{"oa.content.manage", "oa.menu.publish", "oa.reply.manage", "oa.mass.send", "oa.publish"}}
	ctx := provider.WithAccess(t.Context(), a)
	scope := oa.Scope{TenantID: 1, AppID: "wx"}
	for _, tool := range []string{"update_auto_reply", "create_image_job", "publish_menu", "publish_article", "mass_send", "manage_publish_job", "manage_mass_job"} {
		if _, err := mcpAction(ctx, nil, nil, officialreply.Handler{}, scope, tool, false, []byte(`{"appid":"wx","approved":true}`)); !errors.Is(err, provider.ErrForbidden) {
			t.Fatalf("%s accepted caller confirmation: %v", tool, err)
		}
	}
	a.Permissions = nil
	ctx = provider.WithAccess(ctx, a)
	for _, tool := range []string{"prepare_draft_asset", "confirm_draft_asset", "set_draft_cover", "insert_article_image", "quote_image_generation", "create_image_job", "get_image_job", "get_fan_summary", "list_fan_tags", "get_fan_sync_status", "save_menu_draft", "update_auto_reply", "publish_menu", "publish_article", "mass_send", "estimate_mass_audience", "manage_publish_job", "manage_mass_job"} {
		if _, err := mcpAction(ctx, nil, nil, officialreply.Handler{}, scope, tool, true, []byte(`{"appid":"wx"}`)); !errors.Is(err, provider.ErrForbidden) {
			t.Fatalf("%s: %v", tool, err)
		}
	}
}

func TestMCPJobModeCannotBeChangedByInput(t *testing.T) {
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: 1, AppID: "wx", UserID: 2, Binding: "5", Verified: true, FuncIDs: []int{7}, ServiceAccount: true, Permissions: []string{"oa.publish", "oa.mass.send"}})
	scope := oa.Scope{TenantID: 1, AppID: "wx"}
	for _, tc := range []struct{ name, body string }{
		{"publish_article", `{"appid":"wx","media_id":"i","mode":"mass","revision":"v","audience":{"kind":"all"}}`},
		{"publish_article", `{"appid":"wx","media_id":"i"}`},
		{"mass_send", `{"appid":"wx","media_id":"i","revision":"v","mode":"publish"}`},
		{"mass_send", `{"appid":"wx","media_id":"i","revision":"v","audience":{"kind":"openids","openids":["a","b"]}}`},
		{"estimate_mass_audience", `{"appid":"wx","audience":{"kind":"filter","include":["a"]}}`},
	} {
		if _, err := mcpAction(ctx, nil, nil, officialreply.Handler{}, scope, tc.name, true, []byte(tc.body)); err == nil {
			t.Fatal(tc.name, tc.body)
		}
	}
	for _, tc := range []struct {
		tool, mode string
		ok         bool
	}{
		{"manage_publish_job", "mass", false}, {"manage_mass_job", "publish", false}, {"manage_mass_job", "mass", true}, {"manage_publish_job", "publish", true},
	} {
		if mcpJobMatches(tc.tool, tc.mode) != tc.ok {
			t.Fatal(tc)
		}
	}
}

func TestMCPReplyUsesConfirmedIdentityAndRecheck(t *testing.T) {
	revoked := false
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: 1, AppID: "wx", UserID: 2, Binding: "5", Permissions: []string{"oa.reply.manage"}})
	scope := oa.Scope{TenantID: 1, AppID: "wx", Recheck: func(context.Context) error {
		if revoked {
			return provider.ErrForbidden
		}
		return nil
	}}
	writes := 0
	h := officialreply.Handler{Save: func(_ context.Context, tenant int64, app, binding string, cfg officialreply.Config) (officialreply.Config, error) {
		if tenant != 1 || app != "wx" || binding != "5" || cfg.Version != 3 || cfg.Enabled || cfg.Rules == nil {
			t.Fatal(cfg, tenant, app, binding)
		}
		writes++
		return cfg, nil
	}}
	save := func(body string) error {
		_, err := mcpAction(ctx, nil, nil, h, scope, "update_auto_reply", true, []byte(body))
		return err
	}
	const body = `{"appid":"wx","config":{"version":3,"enabled":false,"rules":[]}}`
	if err := save(body); err != nil {
		t.Fatal(err)
	}
	if err := save(`{"appid":"wx","config":{"version":3,"enabled":true}}`); err == nil {
		t.Fatal("incomplete replacement accepted")
	}
	if err := save(`{"appid":"wx","config":{"version":3,"rules":[]}}`); err == nil {
		t.Fatal("missing switch changed reply state")
	}
	revoked = true
	if err := save(body); !errors.Is(err, provider.ErrForbidden) || writes != 1 {
		t.Fatal(writes, err)
	}
}

func TestMCPDraftAssetUsesDirectUpload(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if r.URL.Path != "/api/v1/internal/oa/storage" || json.NewDecoder(r.Body).Decode(&req) != nil || req["use"] != "prepare" || req["appid"] != "wx" || req["actor_id"] != "2" || req["name"] != "image.png" || req["size"] != float64(500) {
			t.Error(req, r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"code":200,"data":{"url":"https://storage.example","ticket":"t","fields":{"key":"k"}}}`)
	}))
	defer upstream.Close()
	client, err := provider.New(upstream.URL, "ak_test", "local-test-key-value-is-not-real")
	if err != nil {
		t.Fatal(err)
	}
	s := oa.New(oa.Deps{Storage: filestorage.New(client)})
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: 1, AppID: "wx", UserID: 2, Binding: "5", Client: client, Permissions: []string{"oa.content.manage"}})
	scope := oa.Scope{TenantID: 1, AppID: "wx", Recheck: func(context.Context) error { return nil }}
	got, err := mcpAction(ctx, s, nil, officialreply.Handler{}, scope, "prepare_draft_asset", false, []byte(`{"appid":"wx","name":"image.png","size":500,"content_type":"image/png"}`))
	raw, _ := json.Marshal(got)
	if err != nil || !strings.Contains(string(raw), "https://storage.example") {
		t.Fatal(string(raw), err)
	}
}

func TestMCPArticleImageUsesOnlyUniqueTextAnchor(t *testing.T) {
	body := `<p>甲<strong>重点</strong></p><p>乙</p>`
	got, err := oa.InsertArticleImage(body, "重点", "42")
	if err != nil || !strings.Contains(got, `</strong></p><p><img data-draft-asset="42"`) || !strings.HasSuffix(got, "<p>乙</p>") {
		t.Fatal(got, err)
	}
	if _, err := oa.InsertArticleImage(body+body, "重点", "42"); err == nil {
		t.Fatal("ambiguous quote")
	}
	if _, err := oa.InsertArticleImage(body, "缺少", "42"); err == nil {
		t.Fatal("missing quote")
	}
	if _, err := oa.InsertArticleImage(body, "", "1<script>"); err == nil {
		t.Fatal("bad asset")
	}
}
