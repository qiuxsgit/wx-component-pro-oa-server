package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
)

func platformDraftFixture(t *testing.T) (*Service, Scope) {
	t.Helper()
	db := testdb.Open(t)
	ids := testdb.IDGen(t, db, "official_platform_draft", "official_draft_push", "official_draft_push_link", "official_publish_job")
	scope := Scope{TenantID: 631409, AppID: "wx-platform-test"}
	service := New(Deps{Jobs: NewRepository(db, ids)})
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_publish_job WHERE tenant_id=?", scope.TenantID)
		testdb.Exec(t, db, "DELETE FROM official_draft_push WHERE tenant_id=?", scope.TenantID)
		testdb.Exec(t, db, "DELETE FROM official_draft_push_link WHERE tenant_id=?", scope.TenantID)
		testdb.Exec(t, db, "DELETE FROM official_platform_draft WHERE tenant_id=?", scope.TenantID)
	})
	return service, scope
}

func TestPlatformDraftIncompleteRoundTrip(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := t.Context()
	draft, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Content: "<h2>产品要点</h2><p>等选封面</p>"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPlatformDraft(ctx, scope, draft.ID)
	if err != nil || got.Articles[0].Title != "" || got.Articles[0].Content != "<h2>产品要点</h2><p>等选封面</p>" ||
		got.Articles[0].ID == "" || got.Revision != draft.Revision {
		t.Fatalf("got %+v, %v", got, err)
	}
	list, total, err := s.ListPlatformDrafts(ctx, scope, 0, 20)
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != draft.ID || list[0].Articles[0].Content != "" {
		t.Fatalf("list: %+v, %d, %v", list, total, err)
	}
}

func TestPlatformDraftScopeAndRevision(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := t.Context()
	draft, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Title: "原文"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPlatformDraft(ctx, Scope{TenantID: scope.TenantID + 1, AppID: scope.AppID}, draft.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign workspace read: %v", err)
	}
	same, err := updateTestTitle(ctx, s, scope, draft, 0, draft.Articles[0].Title)
	if err != nil || same.Revision != draft.Revision {
		t.Fatalf("same revision: %+v, %v", same, err)
	}
	draft.Articles[0].Title = "已改"
	updated, err := updateTestTitle(ctx, s, scope, draft, 0, draft.Articles[0].Title)
	if err != nil || updated.Revision == draft.Revision {
		t.Fatalf("updated: %+v, %v", updated, err)
	}
	if _, err := updateTestTitle(ctx, s, scope, draft, 0, draft.Articles[0].Title); !errors.Is(err, ErrRevision) {
		t.Fatalf("stale revision: %v", err)
	}
}

func TestPlatformDraftCopySelection(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := t.Context()
	source, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Title: "一"}, {Title: "二"}, {Title: "三"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.CopyPlatformDraft(ctx, scope, source.ID, []string{source.Articles[2].ID, source.Articles[0].ID})
	if err != nil || len(result.Articles) != 2 || result.Articles[0].Title != "一" || result.Articles[1].Title != "三" ||
		result.ID == source.ID || result.Articles[0].ID == source.Articles[0].ID || result.Locked || result.PushedRevision != "" {
		t.Fatalf("copy: %+v, %v", result, err)
	}
	if _, err := s.CopyPlatformDraft(ctx, scope, source.ID, nil); err == nil {
		t.Fatal("empty selection accepted")
	}
}

func TestPlatformDraftHTMLKeepsStableAssets(t *testing.T) {
	got := sanitizePlatformContent(`<p onclick="boom()" style="text-align: center">正常<img data-draft-asset="42" src="https://files.example/signed/secret" alt="图"></p><script>boom()</script>`)
	for _, want := range []string{`text-align: center`, `data-draft-asset="42"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, denied := range []string{"onclick", "script", "secret", "/signed/"} {
		if strings.Contains(got, denied) {
			t.Errorf("unsafe %q in %q", denied, got)
		}
	}
}

func TestPlatformLayoutStyles(t *testing.T) {
	got := sanitizePlatformContent(`<p style="border-left: 3px solid rgb(12, 78, 31); padding: 12px; background-color: #effaf7; font-family: serif; border: url(bad); position: fixed"><u><span style="color: #ab3020">周五</span></u></p>`)
	want := `<p style="border-left: 3px solid rgb(12, 78, 31); padding: 12px; background-color: #effaf7; font-family: serif"><u><span style="color: #ab3020">周五</span></u></p>`
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestPlatformParagraphPreset(t *testing.T) {
	raw := `<p data-oa-preset="lead" data-oa-accent="#247568" style="border-left:4px solid #247568;padding:13px 15px">开头</p><p data-oa-preset="blockquote" data-oa-accent="#123abc" style="padding:12px 12px 11px 38px"><a href="https://example.org">引用</a></p><p data-oa-preset="callout" style="border-block-start:3px solid #247568;border:1px solid #112233;padding:12px 14px">提示</p>`
	body := sanitizePlatformContent(raw)
	for _, want := range []string{"data-oa-preset=\"lead\"", "4px solid #247568", "13px 15px", "12px 12px 11px 38px", "border-block-start: 3px", "12px 14px"} {
		if !strings.Contains(body, want) {
			t.Fatalf("lost %s in %s", want, body)
		}
	}
	if got := sanitizePlatformContent(`<p data-oa-preset="x" data-oa-accent="url(bad)" style="padding:50px;border-block-start:5px solid red">内容</p>`); got != "<p>内容</p>" {
		t.Fatal(got)
	}
	root := parsePlatformHTML(body)
	renderWechatPresets(root)
	out := renderPlatformHTML(root)
	if strings.Index(out, "border-top:") < strings.Index(out, "border: 1px solid") {
		t.Fatal("top accent must override shorthand border", out)
	}
	if strings.Contains(out, "data-oa-") || !strings.Contains(out, "font-weight: 600") || !strings.Contains(out, "border-top: 3px") || !strings.Contains(out, "“</span><a") || !strings.Contains(out, "#123abc") {
		t.Fatal(out)
	}
}

func TestPlatformArticleEditsKeepIndependentVersions(t *testing.T) {
	d := PlatformDraft{Revision: "12", Articles: []PlatformArticle{
		{ID: "a", Title: "甲", CoverAssetID: "123"}, {ID: "b", Title: "乙", Digest: "旧", Content: "<section>不要重排</section>"}, {ID: "c", Title: "丙"},
	}}
	for i := range d.Articles {
		d.Articles[i].ArticleRevision = d.Articles[i].revision()
	}
	a, b, c := d.Articles[0], d.Articles[1], d.Articles[2]
	edit := platformEdit{articleID: b.ID, revision: b.ArticleRevision, patch: []byte(`{"title":"乙新","digest":""}`)}
	if i, err := edit.apply(&d); err != nil || i != 1 || d.SavedArticleID != b.ID || d.Articles[0] != a || d.Articles[2] != c || d.Articles[1].Digest != "" || d.Articles[1].Content != b.Content || d.Articles[1].ArticleRevision == b.ArticleRevision {
		t.Fatal(i, d, err)
	}
	d.Revision = "13"
	changedB := d.Articles[1]
	if _, err := edit.apply(&d); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	edit.articleID, edit.revision, edit.patch = a.ID, a.ArticleRevision, []byte(`{"title":"甲新"}`)
	if i, err := edit.apply(&d); err != nil || i != 0 || d.Articles[0].Title != "甲新" || d.Articles[0].CoverAssetID != "123" || d.Articles[1] != changedB || d.Articles[2] != c {
		t.Fatal(i, d, err)
	}
	edit.revision = d.Articles[0].ArticleRevision
	if i, err := edit.apply(&d); err != nil || i != -1 {
		t.Fatal("no-op", i, err)
	}
	d.Locked = true
	if _, err := edit.apply(&d); !errors.Is(err, ErrDraftBusy) {
		t.Fatal("lock", err)
	}
}

func TestPlatformArticleStructure(t *testing.T) {
	d := PlatformDraft{Revision: "2", Articles: []PlatformArticle{{ID: "b"}}}
	add := platformEdit{revision: "1", beforeID: "b", add: &PlatformArticle{ID: "a"}}
	if _, err := add.apply(&d); !errors.Is(err, ErrRevision) {
		t.Fatal("stale", err)
	}
	add.revision = "2"
	if i, err := add.apply(&d); err != nil || i != 0 || d.SavedArticleID != "a" || d.Articles[1].ID != "b" {
		t.Fatal(i, d, err)
	}
	remove := platformEdit{revision: "2", articleID: "a"}
	if i, err := remove.apply(&d); err != nil || i != 0 || len(d.Articles) != 1 || d.Articles[0].ID != "b" {
		t.Fatal(i, d, err)
	}
	if _, err := remove.apply(&d); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted", err)
	}
	remove.articleID = "b"
	if _, err := remove.apply(&d); err == nil {
		t.Fatal("removed last article")
	}
	add.beforeID = "missing"
	if _, err := add.apply(&d); !errors.Is(err, ErrNotFound) {
		t.Fatal("insert before missing", err)
	}
	d.Articles = make([]PlatformArticle, 8)
	add.beforeID = ""
	if _, err := add.apply(&d); err == nil {
		t.Fatal("accepted ninth article")
	}
}

func TestPlatformArticleDiffUsesStableIDs(t *testing.T) {
	d := PlatformDraft{Revision: "3", Articles: []PlatformArticle{{ID: "a", Title: "新"}, {ID: "b"}, {ID: "c", Title: "旧"}}}
	if got := d.changes(nil); got.Articles[0].Status != "added" {
		t.Fatal(got)
	}
	d.PushedRevision = "2"
	if got := d.changes(nil); got.Articles[0].Status != "unknown" {
		t.Fatal(got)
	}
	got := d.changes([]PlatformArticle{{ID: "a", Title: "旧"}, {ID: "b", ArticleURL: "dynamic"}, {ID: "d", Title: "旧"}})
	if len(got.Articles) != 4 || got.Revision != "3" || got.Articles[0].Status != "changed" || got.Articles[1].Status != "unchanged" || got.Articles[2].Status != "added" || got.Articles[3].Status != "removed" || got.Articles[3].ID != "d" {
		t.Fatal(got)
	}
	if changes := got.Articles[0].Changes; len(changes) != 1 || changes[0].Field != "title" || changes[0].Before != "旧" || changes[0].After != "新" {
		t.Fatal(changes)
	}
}

func TestPlatformArticleSavesAndPushStart(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := t.Context()
	d, err := s.CreatePlatformArticle(ctx, scope, PlatformArticleInput{})
	if err != nil || d.SavedArticleID == "" {
		t.Fatal(d, err)
	}
	a := d.Articles[0]
	d, err = s.AddPlatformArticle(ctx, scope, d.ID, d.Revision, "", PlatformArticleInput{})
	if err != nil || d.Articles[0] != a || len(d.Articles) != 2 {
		t.Fatal(d, err)
	}
	b := d.Articles[1]
	update := func(article PlatformArticle) (PlatformDraft, error) {
		return s.UpdatePlatformArticle(ctx, scope, d.ID, article.ID, article.ArticleRevision, PlatformArticleInput{"title": []byte(`"改"`)})
	}
	updated, err := update(b)
	if err != nil || updated.Articles[0] != a {
		t.Fatal(updated, err)
	}
	if _, err := update(b); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	updated, err = update(a)
	if err != nil || updated.Articles[0].Title != "改" || updated.Articles[1].Title != "改" {
		t.Fatal(updated, err)
	}
	if err := s.Jobs.startPush(ctx, scope, d.ID, &pushAttempt{Version: d.version, State: "pushing", StartedAt: time.Now()}); !errors.Is(err, ErrRevision) {
		t.Fatal("stale push", err)
	}
	d, err = s.RemovePlatformArticle(ctx, scope, d.ID, b.ID, updated.Revision)
	if err != nil || len(d.Articles) != 1 || d.Articles[0] != updated.Articles[0] {
		t.Fatal(d, err)
	}
	if _, err := update(b); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func updateTestTitle(ctx context.Context, s *Service, scope Scope, draft PlatformDraft, index int, title string) (PlatformDraft, error) {
	a := draft.Articles[index]
	text, _ := json.Marshal(title)
	return s.UpdatePlatformArticle(ctx, scope, draft.ID, a.ID, a.ArticleRevision, PlatformArticleInput{"title": text})
}

func TestPlatformDraftTitleSearchPaginatesMatchesOnly(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := t.Context()
	d, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Title: "头条"}, {Title: "进度 50%_已确认"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Title: "进度 501", Content: "进度 50%_已确认"}}); err != nil {
		t.Fatal(err)
	}
	list, total, err := s.ListPlatformDrafts(ctx, scope, 0, 1, " 50%_ ")
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != d.ID {
		t.Fatal(list, total, err)
	}
	list, total, err = s.ListPlatformDrafts(ctx, scope, 1, 1, "进度")
	if err != nil || total != 2 || len(list) != 1 {
		t.Fatal(list, total, err)
	}
}

func TestPlatformArticlePatchValidatesOnlySubmittedFields(t *testing.T) {
	s := new(Service)
	a := PlatformArticle{ID: "a", Title: "旧", CoverAssetID: "8", NeedOpenComment: 1}
	a.ArticleRevision = a.revision()
	d := PlatformDraft{Articles: []PlatformArticle{a}}
	input := PlatformArticleInput{"content": []byte(`"<p onclick='bad'>新正文</p>"`), "need_open_comment": []byte("0")}
	patch, err := s.prepareArticlePatch(t.Context(), Scope{}, input)
	if err != nil {
		t.Fatal(err)
	}
	edit := platformEdit{articleID: a.ID, revision: a.ArticleRevision, patch: patch}
	if _, err = edit.apply(&d); err != nil {
		t.Fatal(err)
	}
	got := d.Articles[0]
	if got.Content != "<p>新正文</p>" || got.NeedOpenComment != 0 || got.CoverAssetID != "8" || got.Title != "旧" {
		t.Fatal(got)
	}
	for _, bad := range []PlatformArticleInput{
		{"locked": []byte("true")}, {"article_revision": []byte(`"x"`)}, {"articles": []byte("[]")},
		{"title": []byte("null")}, {"only_fans_can_comment": []byte("2")}, {"cover_asset_id": []byte(`"-5"`)},
	} {
		if _, err = s.prepareArticlePatch(t.Context(), Scope{}, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestPlatformTableHTML(t *testing.T) {
	raw := `<table><tbody><tr><th colspan="2" style="vertical-align: top">标题</th></tr><tr><td rowspan="2" style="vertical-align: bottom; width: 52%">甲</td><td>乙</td></tr><tr><td>丙</td></tr></tbody></table>`
	if got := sanitizePlatformContent(raw); got != raw || sanitizePlatformContent(got) != got {
		t.Fatal(got)
	}
	bad := `<p rowspan="2" style="vertical-align: top">正文</p><table><tr><td colspan="99999999" rowspan="-1" style="vertical-align: url(foo)">安全</td></tr></table>`
	if got := sanitizePlatformContent(bad); got != `<p>正文</p><table><tbody><tr><td>安全</td></tr></tbody></table>` {
		t.Fatal(got)
	}
}

func TestTableColumnProportions(t *testing.T) {
	body := sanitizePlatformContent(`<table><tr><td colspan="2" data-oa-widths="52,24">甲</td><td data-oa-widths="url(bad)">乙</td></tr></table>`)
	if !strings.Contains(body, `data-oa-widths="52,24"`) || strings.Contains(body, "bad") {
		t.Fatal(body)
	}
	root := parsePlatformHTML(body)
	renderWechatPresets(root)
	if strings.Contains(renderPlatformHTML(root), "data-oa-widths") {
		t.Fatal("editor metadata sent to WeChat")
	}
}
