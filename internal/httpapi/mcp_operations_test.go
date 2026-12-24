package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestMCPReadOnlyOperations(t *testing.T) {
	a := provider.Access{UserID: 9, TenantID: 2, AppID: "wx", Binding: "binding", Verified: true, FuncIDs: []int{7, 11}}
	ctx := provider.WithAccess(t.Context(), a)
	scope := oa.Scope{TenantID: 2, AppID: "wx"}
	replies := officialreply.Handler{Load: func(_ context.Context, tenantID int64, appID, binding string) (officialreply.Config, error) {
		if tenantID != 2 || appID != "wx" || binding != "binding" {
			t.Fatal("wrong binding")
		}
		return officialreply.Config{Enabled: true, Version: 5, Rules: []officialreply.Rule{{Enabled: true, Trigger: "exact", Keywords: []string{"Hello"}, Reply: officialreply.Reply{Type: "text", Content: "saved"}}}}, nil
	}}
	service := oa.New(oa.Deps{Profiles: &provider.Client{}})
	for _, tc := range []struct{ name, body, want string }{
		{"get_oa_capabilities", `{}`, `"publish":{"available":true}`},
		{"get_auto_reply", `{}`, `"version":5`},
		{"test_auto_reply", `{"kind":"text","value":" hello "}`, `"index":0`},
		{"test_auto_reply", `{"kind":"click","value":"hello"}`, `"index":-1`},
	} {
		got, err := readMCPOperation(ctx, service, nil, replies, scope, tc.name, []byte(tc.body))
		out, _ := json.Marshal(got)
		if err != nil || !strings.Contains(string(out), tc.want) {
			t.Fatal(tc.name, string(out), err)
		}
	}
	for _, name := range []string{"get_mass_analytics", "get_analytics_report", "get_article_analytics", "delete_material", "send_mass", "publish_menu", "save_auto_reply"} {
		if _, err := readMCPOperation(ctx, service, nil, replies, scope, name, []byte(`{"msgid":"1"}`)); !errors.Is(err, provider.ErrForbidden) {
			t.Fatal(name, err)
		}
	}
	if _, err := readMCPOperation(ctx, service, nil, replies, scope, "get_auto_reply", []byte(`{"appid":"other"}`)); !errors.Is(err, provider.ErrForbidden) {
		t.Fatal("foreign app", err)
	}
}

func TestMCPJobAndAnalyticsPrivacy(t *testing.T) {
	now := time.Now().UTC()
	job := oa.PublishJob{ID: 9007199254740993, Status: "failed", FailureReason: "审核未通过", SubmitMessage: "secret", ResultConfirmedAt: &now,
		Articles: []wxopen.OfficialArticle{{"content": []byte(`"secret"`)}},
		Delivery: oa.Delivery{Mode: "mass", OperatorName: "secret", AudienceLabel: "secret", Batches: []oa.Batch{{Reason: "secret"}}}}
	out, _ := json.Marshal(mcpJob(job))
	if strings.Contains(string(out), "secret") || !strings.Contains(string(out), `"9007199254740993"`) || !strings.Contains(string(out), "审核未通过") {
		t.Fatal(string(out))
	}
	report := oa.AnalyticsReport{End: "2026-12-23", Missing: true, Delayed: true, Articles: []oa.ArticleStats{{MsgID: "a"}, {MsgID: "b", Title: "other"}}, Mass: []oa.MassStats{{ID: "one", Target: "secret"}}}
	for _, tc := range []struct{ name, want string }{
		{"get_article_analytics", `"msgid":"a"`}, {"get_mass_analytics", `"id":"one"`}, {"get_analytics_report", `"days"`},
	} {
		res, err := mcpAnalytics(report, tc.name, "a")
		out, _ := json.Marshal(res)
		if err != nil || strings.Contains(string(out), "secret") || !strings.Contains(string(out), tc.want) || !strings.Contains(string(out), `"missing":true`) || !strings.Contains(string(out), `"delayed":true`) || !strings.Contains(string(out), "2026-12-23") {
			t.Fatal(tc.name, string(out), err)
		}
		if tc.name == "get_article_analytics" && strings.Contains(string(out), "other") {
			t.Fatal(string(out))
		}
	}
}

type mcpReadTokens struct{}

func (mcpReadTokens) Token(context.Context, string) (string, error) { return "test", nil }
func (mcpReadTokens) Invalidate(context.Context, string) error      { return nil }

func TestMCPWechatReadsExcludeDownloadsAndListBodies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID    string `json:"media_id"`
			Count int    `json:"count"`
		}
		if r.Method == "POST" {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch r.URL.Path {
		case "/cgi-bin/material/batchget_material", "/cgi-bin/freepublish/batchget":
			if body.Count > 20 || body.Count < 1 {
				t.Error(body.Count)
			}
			_, _ = w.Write([]byte(`{"item":[{"media_id":"wx1","url":"secret","content":{"news_item":[{"title":"标题","content":"secret","openid":"secret"}]}}],"total_count":1}`))
		case "/cgi-bin/material/get_material", "/cgi-bin/freepublish/getarticle":
			if body.ID == "video" {
				_, _ = w.Write([]byte(`{"down_url":"secret"}`))
				return
			}
			_, _ = w.Write([]byte(`{"news_item":[{"title":"标题","content":"正文","openid":"secret"}]}`))
		case "/cgi-bin/menu/get":
			_, _ = w.Write([]byte(`{"menu":{"button":[{"name":"菜单","type":"click","key":"reply"}]}}`))
		default:
			t.Errorf("unexpected operation %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s := oa.New(oa.Deps{Wx: wxopen.NewClient(wxopen.WithBaseURL(server.URL)), Profiles: &provider.Client{}, Tokens: mcpReadTokens{}})
	ctx := provider.WithAccess(t.Context(), provider.Access{UserID: 9, TenantID: 2, AppID: "wx", Binding: "binding", FuncIDs: []int{7, 11, 15}})
	menus := officialmenu.New(nil, nil, s)
	scope := oa.Scope{TenantID: 2, AppID: "wx"}
	for _, tc := range []struct{ name, args, want string }{
		{"list_materials", `{"kind":"news","limit":50}`, "标题"}, {"list_published_articles", `{}`, "标题"},
		{"get_material", `{"media_id":"news"}`, "正文"}, {"get_published_article", `{"article_id":"a"}`, "正文"},
		{"get_live_menu", `{}`, "菜单"},
	} {
		got, err := readMCPOperation(ctx, s, menus, officialreply.Handler{}, scope, tc.name, []byte(tc.args))
		out, _ := json.Marshal(got)
		if err != nil || strings.Contains(string(out), "secret") || !strings.Contains(string(out), tc.want) {
			t.Fatal(tc.name, string(out), err)
		}
	}
	if _, err := readMCPOperation(ctx, s, menus, officialreply.Handler{}, scope, "get_material", []byte(`{"media_id":"video"}`)); err == nil {
		t.Fatal("non-news material accepted")
	}
}
