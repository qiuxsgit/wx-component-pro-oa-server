package officialcontent

import (
	"errors"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"slices"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestLibraryMetadata(t *testing.T) {
	var m libraryMeta
	if err := m.apply(Organization{Action: "favorite", Value: true}, "15"); err != nil {
		t.Fatal(err)
	}
	if !m.Stars["15"] || m.Stars["16"] {
		t.Fatal(m)
	}
	for range 2 {
		if err := m.apply(Organization{Action: "add_tags", Tags: []string{" 开发 ", "验收"}}, "15"); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(m.Tags, []string{"开发", "验收"}) {
		t.Fatal(m)
	}
}
func TestLibraryGrouping(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := provider.WithAccess(t.Context(), provider.Access{UserID: 1, Permissions: []string{"oa.content.manage"}})
	d, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Title: "一"}, {Title: "二"}, {Title: "三", Content: "<p>核对<strong>回调地址</strong></p>"}})
	if err != nil {
		t.Fatal(err)
	}
	target := LibraryTarget{DraftID: d.ID, ArticleID: d.Articles[2].ID}
	get := func(q LibraryQuery) LibraryPage {
		q.Limit = 20
		page, e := s.ArticleLibrary(ctx, scope, q)
		if e != nil {
			t.Fatal(e)
		}
		return page
	}
	p := get(LibraryQuery{Q: "回调地址"})
	if p.Total != 1 || len(p.Items[0].Articles) != 1 || p.Items[0].Articles[0].Position != 3 {
		t.Fatal(p)
	}
	if err = s.Organize(ctx, scope, Organization{Action: "archive", Value: true, Targets: []LibraryTarget{target, {DraftID: d.ID + 1, ArticleID: target.ArticleID}}}); err == nil || get(LibraryQuery{}).Counts.All != 3 {
		t.Fatal("mixed writes")
	}
	if err = s.Organize(ctx, scope, Organization{Action: "archive", Value: true, Targets: []LibraryTarget{target}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPlatformDraft(ctx, scope, d.ID)
	if err != nil || got.Revision != d.Revision || got.Locked != d.Locked || get(LibraryQuery{View: "archived"}).Total != 1 {
		t.Fatal(got, err)
	}
}

func TestLibraryScope(t *testing.T) {
	s, a := platformDraftFixture(t)
	member := provider.Access{TenantID: a.TenantID, AppID: a.AppID, Binding: "active", UserID: 27, Permissions: []string{"oa.content.manage"}}
	ctx := provider.WithAccess(t.Context(), member)
	d, err := s.CreatePlatformDraft(ctx, a, []PlatformArticle{{Title: "单篇一"}, {Title: "次条", Author: "作者二", Content: "<p>正文&amp;优惠</p>"}})
	if err != nil {
		t.Fatal(err)
	}
	key := d.Articles[1].ID
	op := Organization{Action: "category", Targets: []LibraryTarget{{DraftID: d.ID, ArticleID: key}}, Category: "示例"}
	if err = s.Organize(ctx, a, op); err != nil {
		t.Fatal(err)
	}
	op.Action = "tags"
	op.Tags = []string{"测试"}
	if err = s.Organize(ctx, a, op); err != nil {
		t.Fatal(err)
	}
	filtered, e := s.ArticleLibrary(ctx, a, LibraryQuery{View: "recent", Tag: "测试", State: "writing", From: "2021-01-01", Limit: 20})
	if e != nil || len(filtered.Items) != 1 || len(filtered.Items[0].Articles) != 1 || len(filtered.Tags) != 1 {
		t.Fatal(filtered, e)
	}
	op.Action = "favorite"
	op.Value = true
	if err = s.Organize(ctx, a, op); err != nil {
		t.Fatal(err)
	}
	q := LibraryQuery{Limit: 1, View: "favorites", Category: "示例", Q: "正文&优惠"}
	first, err := s.ArticleLibrary(ctx, a, q)
	if err != nil || first.Total != 1 || len(first.Items) != 1 || first.Items[0].Articles[0].ID != key {
		t.Fatal(first, err)
	}
	member.UserID = 28
	member.Permissions = nil
	other := provider.WithAccess(t.Context(), member)
	none, err := s.ArticleLibrary(other, a, q)
	if err != nil || none.Counts.Favorites != 0 || none.Total != 0 {
		t.Fatal(none, err)
	}
	op.Action = "archive"
	if err = s.Organize(other, a, op); !errors.Is(err, provider.ErrForbidden) {
		t.Fatal(err)
	}
	copyDraft, err := s.CopyPlatformDraft(ctx, a, d.ID, []string{key})
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.ArticleLibrary(ctx, a, LibraryQuery{Limit: 1, Category: "示例", Q: "作者二"})
	if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].ID != copyDraft.ID || page.Items[0].Articles[0].Favorite {
		t.Fatal(page, err)
	}
	old, err := s.ArticleLibrary(ctx, a, LibraryQuery{Limit: 1, Offset: 1, Category: "示例"})
	if err != nil || old.Total != 2 || old.Items[0].ID != d.ID {
		t.Fatal(old, err)
	}

}

func TestLibrarySharedBatchAndPublishing(t *testing.T) {
	s, a := platformDraftFixture(t)
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: a.TenantID, AppID: a.AppID, UserID: 7, Binding: "current", Permissions: []string{"oa.content.manage"}})
	draft := func(scope Scope) LibraryTarget {
		d, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Title: "原稿"}})
		if err != nil {
			t.Fatal(err)
		}
		return LibraryTarget{DraftID: d.ID, ArticleID: d.Articles[0].ID}
	}
	local := draft(a)
	other := draft(Scope{TenantID: a.TenantID, AppID: "other"})
	op := Organization{Action: "archive", Targets: []LibraryTarget{local, other}, Value: true}
	if err := s.Organize(ctx, a, op); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	read := func(view string) LibraryPage {
		p, e := s.ArticleLibrary(ctx, a, LibraryQuery{View: view, Limit: 20})
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	if p := read("all"); p.Total != 1 || p.Counts.Archived != 0 {
		t.Fatal(p)
	}
	testdb.Exec(t, s.Jobs.db, "UPDATE official_platform_draft SET pushed_version=version,wechat_state='pushed',wechat_media_id='media_test' WHERE id=?", local.DraftID)
	now := time.Now().UTC()
	j := PublishJob{tenantID: a.TenantID, appID: a.AppID, MediaID: "media_test", PlatformDraftID: local.DraftID, PlatformRevision: "1", Status: "pending", SubmittedAt: now, private: taskData{Binding: "current"}}
	j.ScheduledAt = &now
	if err := s.Jobs.create(ctx, &j); err != nil {
		t.Fatal(err)
	}
	op.Targets = []LibraryTarget{local}
	if err := s.Organize(ctx, a, op); err != nil {
		t.Fatal(err)
	}
	if p := read("archived"); p.Total != 1 || p.Items[0].State != "scheduled" {
		t.Fatal(p)
	}
	testdb.Exec(t, s.Jobs.db, "UPDATE official_platform_draft SET locked=1,wechat_state='published' WHERE id=?", local.DraftID)
	op.Action = "tags"
	op.Tags = []string{"归档"}
	if err := s.Organize(ctx, a, op); err != nil {
		t.Fatal(err)
	}
	d, e := s.ReadPlatformDraft(ctx, a, local.DraftID)
	if e != nil || !d.Locked || d.PublishJobID != j.ID || d.Revision != "1" || d.PushedRevision != "1" {
		t.Fatal(d, e)
	}
}
