package officialcontent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func testPushArticles() []PlatformArticle {
	return []PlatformArticle{
		{Title: "一", Content: "<p><strong>第一篇</strong></p>", Digest: "可在多篇发布回查中省略的摘要", ThumbMediaID: "cover"},
		{Title: "二", Content: "<p>第二篇</p>", ThumbMediaID: "cover"},
	}
}

func TestWechatHarmlessRewriteDoesNotConflict(t *testing.T) {
	bodyA := PlatformArticle{Title: "一", Content: "<p><strong>正文</strong><img src='https://mmbiz.qpic.cn/a?wxfrom=5'></p>", ThumbMediaID: "cover"}
	bodyB := bodyA
	bodyB.Content = "<section><p><b>正文</b><img data-src='https://mmbiz.qpic.cn/a?wxfrom=8' src='https://res.wx.qq.com/placeholder'></p></section>"
	a, b := platformWechatArticle(bodyA), platformWechatArticle(bodyB)
	if wechatArticleFingerprint(a) != wechatArticleFingerprint(b) {
		t.Fatal("equivalent WeChat formatting produced different fingerprints")
	}
	bodyB.Content += "<iframe src='https://v.qq.com/iframe/example'></iframe>"
	if wechatArticleFingerprint(a) == wechatArticleFingerprint(platformWechatArticle(bodyB)) {
		t.Fatal("external video was ignored")
	}
	bodyB.Content = bodyA.Content
	bodyB.Title = "外部改动"
	if wechatArticleFingerprint(a) == wechatArticleFingerprint(platformWechatArticle(bodyB)) {
		t.Fatal("real edit was ignored")
	}
}

func checkPushMatch(t *testing.T, s *Service, scope Scope, draft PlatformDraft, articles []wxopen.OfficialArticle, want bool) {
	t.Helper()
	detail := formatDraft(draft.WechatMediaID, articles)
	if err := s.DraftStatus(t.Context(), scope, &detail); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Matched bool `json:"push_matched"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if !detail.PlatformCurrent || detail.PlatformRevision != draft.Revision || detail.PlatformChanged || result.Matched != want {
		t.Fatalf("current=%t revision=%s platform changed=%t matched=%t, want matched=%t", detail.PlatformCurrent, detail.PlatformRevision, detail.PlatformChanged, result.Matched, want)
	}
}

func TestPushUsesWechatReadbackAsBaseline(t *testing.T) {
	s, scope := platformDraftFixture(t)
	article := testPushArticles()[0]
	article.Content = `<p style="color: #777">正文</p>` + compactLink
	remote := article
	remote.Digest = "微信自动生成的摘要"
	remote.Content = `<section style="margin:0"><p style="color:#777;">正文</p></section>` + compactReadback
	group := wxopen.OfficialArticleGroup{Articles: []wxopen.OfficialArticle{platformWechatArticle(remote)}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/add":
			_, _ = w.Write([]byte(`{"media_id":"compact-test"}`))
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(group)
		default:
			t.Errorf("unexpected call: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(server.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	scope.Recheck = func(context.Context) error { return nil }
	ctx := t.Context()
	draft, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{article})
	if err != nil {
		t.Fatal(err)
	}
	draft, err = s.PushPlatformDraft(ctx, scope, draft.ID, draft.Revision)
	if err != nil || draft.WechatState != "pushed" || draft.wechatRevision != revision(wechatDraftFingerprints(group.Articles)) {
		t.Fatalf("readback: %s %s %v", draft.WechatState, draft.PushError, err)
	}
	checkPushMatch(t, s, scope, draft, group.Articles, true)
	edited := remote
	edited.Content = "<p>手机预览后外部修改</p>"
	checkPushMatch(t, s, scope, draft, []wxopen.OfficialArticle{platformWechatArticle(edited)}, false)
	selected := formatDraft(draft.WechatMediaID, group.Articles)
	// A later change on WeChat must still stop publication, even if it only affects layout.
	remote.Content = "<section style='color:red'>" + remote.Content + "</section>"
	group.Articles[0] = platformWechatArticle(remote)
	if _, err := s.StartPublication(publishContext(ctx), scope, PublishInput{MediaID: selected.MediaID, Revision: selected.Revision}); !errors.Is(err, ErrRevision) {
		t.Fatalf("published an externally modified draft: %v", err)
	}
}

func TestPushSucceedsWhenWechatReadbackFails(t *testing.T) {
	s, scope := platformDraftFixture(t)
	var remote wxopen.OfficialArticleGroup
	var failRead bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/add":
			var body struct{ Articles []wxopen.OfficialArticle }
			_ = json.NewDecoder(r.Body).Decode(&body)
			remote.Articles = body.Articles
			failRead = true
			_, _ = w.Write([]byte(`{"media_id":"readback-test"}`))
		case "/cgi-bin/draft/update":
			var body struct{ Articles wxopen.OfficialArticle }
			_ = json.NewDecoder(r.Body).Decode(&body)
			remote.Articles[0] = body.Articles
			failRead = true
			_, _ = w.Write([]byte(`{"errcode":0}`))
		case "/cgi-bin/draft/get":
			if failRead {
				failRead = false
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(remote)
		case "/cgi-bin/freepublish/submit":
			_, _ = w.Write([]byte(`{"publish_id":"900813"}`))
		case "/cgi-bin/freepublish/get":
			_, _ = w.Write([]byte(`{"publish_status":1}`))
		default:
			t.Errorf("unexpected call: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(server.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	scope.Recheck = func(context.Context) error { return nil }
	ctx := t.Context()
	d, err := s.CreatePlatformDraft(ctx, scope, testPushArticles()[:1])
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if i == 1 {
			d.Articles[0].Title = "新标题"
			d, err = updateTestTitle(ctx, s, scope, d, 0, d.Articles[0].Title)
			if err != nil {
				t.Fatal(err)
			}
		}
		d, err = s.PushPlatformDraft(ctx, scope, d.ID, d.Revision)
		if err != nil || d.WechatState != "pushed" || d.PushedRevision != d.Revision || d.WechatMediaID != "readback-test" || d.PushError != "" {
			t.Fatalf("push %d: %s %s %v", i, d.WechatState, d.PushError, err)
		}
	}
	checkPushMatch(t, s, scope, d, remote.Articles, false)
	if _, err := submitWechatFixture(t, s, scope, d); err != nil {
		t.Fatal(err)
	}
}

func TestReadbackKeepsArticleContent(t *testing.T) {
	original := testPushArticles()[0]
	original.Content = `<p>正文<a href="https://example.com/a">阅读</a></p>` + miniCard + imageCard
	sent := platformWechatArticle(original)
	for _, body := range []string{
		`<p>改写<a href="https://example.com/a">阅读</a></p>` + miniCard + imageCard,
		`<p>正文<a href="https://example.com/b">阅读</a></p>` + miniCard + imageCard,
		original.Content + `<iframe src="https://v.qq.com/video"></iframe>`,
	} {
		changed := original
		changed.Content = body
		if matchesReadback(sent, platformWechatArticle(changed)) {
			t.Errorf("missed article change: %s", body)
		}
	}
}

func TestPushRecoversPartialWechatUpdate(t *testing.T) {
	s, scope := platformDraftFixture(t)
	var remote []wxopen.OfficialArticle
	var updates []int
	failSecond := false
	wechat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/add":
			var body struct{ Articles []wxopen.OfficialArticle }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			remote = body.Articles
			_, _ = w.Write([]byte(`{"media_id":"wechat-draft"}`))
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: remote})
		case "/cgi-bin/draft/update":
			var body struct {
				Index    int
				Articles wxopen.OfficialArticle
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			updates = append(updates, body.Index)
			if body.Index == 1 && failSecond {
				_, _ = w.Write([]byte(`{"errcode":45009,"errmsg":"quota"}`))
				return
			}
			remote[body.Index] = body.Articles
			remote[body.Index]["content"], _ = json.Marshal(`<section style="padding:0">` + articleText(body.Articles, "content") + "</section>")
			_, _ = w.Write([]byte(`{"errcode":0}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer wechat.Close()
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(wechat.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	ctx := t.Context()
	scope.Recheck = func(_ context.Context) error { return nil }
	d, err := s.CreatePlatformDraft(ctx, scope, testPushArticles())
	if err != nil {
		t.Fatal(err)
	}
	d, err = s.PushPlatformDraft(ctx, scope, d.ID, d.Revision)
	if err != nil || d.PushedRevision != d.Revision || d.WechatMediaID != "wechat-draft" {
		t.Fatalf("first push %+v, %v", d, err)
	}
	for i := range d.Articles {
		d, err = updateTestTitle(ctx, s, scope, d, i, d.Articles[i].Title+"更新")
		if err != nil {
			t.Fatal(err)
		}
	}
	failSecond = true
	partial, err := s.PushPlatformDraft(ctx, scope, d.ID, d.Revision)
	if err != nil || partial.WechatState != "partial" || partial.PushedRevision == partial.Revision {
		t.Fatalf("partial %+v, %v", partial, err)
	}
	changes, err := s.PlatformDraftChanges(ctx, scope, d.ID, d.Revision)
	if err != nil || changes.Articles[0].Status != "changed" || changes.Articles[1].Status != "changed" {
		t.Fatal("partial push replaced baseline", changes, err)
	}
	failSecond = false
	final, err := s.PushPlatformDraft(ctx, scope, d.ID, d.Revision)
	if err != nil || final.PushedRevision != final.Revision || !reflect.DeepEqual(updates, []int{0, 1, 1}) {
		t.Fatalf("retry %+v, calls %v, %v", final, updates, err)
	}
}

func TestUnknownPushNeedsReconcile(t *testing.T) {
	article := platformWechatArticle(testPushArticles()[0])
	sent := []wxopen.OfficialArticle{article}
	start := time.Now().Truncate(time.Second)
	item := wxopen.OfficialItem{MediaID: "id", Update: start.Unix()}
	rewritten := testPushArticles()[0]
	rewritten.Content = "<p style='margin:0'><b>第一篇</b></p>"
	item.Content.Articles = []wxopen.OfficialArticle{platformWechatArticle(rewritten)}
	if !pushCandidateMatches(pushAttempt{Articles: sent, StartedAt: start}, item) {
		t.Fatal("matching timestamp and content was not recognized")
	}
	item.Update = start.Add(-time.Hour).Unix()
	if pushCandidateMatches(pushAttempt{Articles: sent, StartedAt: start}, item) {
		t.Fatal("unrelated old draft matched")
	}
}

func TestPushRevisionIsStableDuringSave(t *testing.T) {
	s, scope := platformDraftFixture(t)
	var sent []wxopen.OfficialArticle
	var draft PlatformDraft
	var latest PlatformDraft
	wechat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/add":
			var body struct{ Articles []wxopen.OfficialArticle }
			_ = json.NewDecoder(r.Body).Decode(&body)
			sent = body.Articles
			var err error
			latest, err = updateTestTitle(r.Context(), s, scope, draft, 0, "推送时另存的版本")
			if err != nil {
				t.Error(err)
			}
			_, _ = w.Write([]byte(`{"media_id":"saving-draft"}`))
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: sent})
		}
	}))
	defer wechat.Close()
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(wechat.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	scope.Recheck = func(_ context.Context) error { return nil }
	var err error
	draft, err = s.CreatePlatformDraft(t.Context(), scope, testPushArticles())
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.PushPlatformDraft(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil || result.PushedRevision != draft.Revision || result.Revision != latest.Revision ||
		result.Articles[0].Title != "推送时另存的版本" {
		t.Fatalf("concurrent save: %+v, %v (draft %s)", result, err, strconv.FormatInt(draft.ID, 10))
	}
	changes, err := s.PlatformDraftChanges(t.Context(), scope, draft.ID, result.Revision)
	if err != nil || changes.Articles[0].Status != "changed" || changes.Articles[0].Changes[0].Before != draft.Articles[0].Title {
		t.Fatal("wrong snapshot", changes, err)
	}
}

func TestPushConvertsOversizeInlineImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1500, 1200))
	rng := rand.New(rand.NewPCG(1, 2))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1500; x++ {
			n := rng.Uint32()
			img.SetRGBA(x, y, color.RGBA{R: byte(n), G: byte(n >> 8), B: byte(n >> 16), A: 255})
		}
	}
	var original bytes.Buffer
	if err := png.Encode(&original, img); err != nil {
		t.Fatal(err)
	}
	data, name, err := inlineWechatImage(original.Bytes(), "draft.png")
	if err != nil || name != "draft.jpg" || len(data) > 1<<20 || http.DetectContentType(data) != "image/jpeg" {
		t.Fatalf("inline conversion: %s, %d bytes, %v", name, len(data), err)
	}
}

func TestPushClearsStaleInFlightStateOnRead(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := t.Context()
	d, err := s.CreatePlatformDraft(ctx, scope, testPushArticles())
	if err != nil {
		t.Fatal(err)
	}
	attempt := pushAttempt{Version: d.version, State: "pushing", StartedAt: time.Now().Add(-time.Minute)}
	if err := s.Jobs.startPush(ctx, scope, d.ID, &attempt); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.ReadPlatformDraft(ctx, scope, d.ID)
	if err != nil || snapshot.WechatState != "pushing" {
		t.Fatal("read changed stale push", snapshot, err)
	}
	d, err = s.GetPlatformDraft(ctx, scope, d.ID)
	if err != nil || d.WechatState != "unknown" {
		t.Fatalf("stale stage: %+v, %v", d, err)
	}
}

func TestPushReusesWechatDraftAfterLegacyReadbackConflict(t *testing.T) {
	s, scope := platformDraftFixture(t)
	var remote []wxopen.OfficialArticle
	adds := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/add":
			adds++
			var body struct{ Articles []wxopen.OfficialArticle }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			remote = body.Articles
			remote[0]["title"], _ = json.Marshal("微信后台的改动")
			_, _ = w.Write([]byte(`{"media_id":"externally-edited-draft"}`))
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: remote})
		default:
			t.Errorf("unexpected write after conflict: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(server.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	scope.Recheck = func(_ context.Context) error { return nil }
	d, err := s.CreatePlatformDraft(t.Context(), scope, testPushArticles())
	if err != nil {
		t.Fatal(err)
	}
	pushed, err := s.PushPlatformDraft(t.Context(), scope, d.ID, d.Revision)
	if err != nil || pushed.WechatState != "pushed" || pushed.PushError != "" || pushed.PushedRevision != d.Revision {
		t.Fatalf("push: %s %s %v", pushed.WechatState, pushed.PushError, err)
	}
	// Old versions recorded the successful write as a conflict, with the ID only on the attempt.
	if _, err := s.Jobs.db.ExecContext(t.Context(), `UPDATE official_draft_push SET state='conflict',baseline='null' WHERE draft_id=?`, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Jobs.db.ExecContext(t.Context(), `UPDATE official_platform_draft SET wechat_media_id='',wechat_state='conflict',
		pushed_version=0,wechat_revision='',push_error='旧版回读冲突' WHERE id=?`, d.ID); err != nil {
		t.Fatal(err)
	}
	id, current, err := s.PlatformDraftLink(t.Context(), scope, "externally-edited-draft")
	if err != nil || id != d.ID || !current {
		t.Fatalf("legacy link: %d, %t, %v", id, current, err)
	}
	for range 2 {
		pushed, err := s.PushPlatformDraft(t.Context(), scope, d.ID, d.Revision)
		if err != nil || pushed.WechatState != "pushed" || pushed.PushError != "" || pushed.WechatMediaID != "externally-edited-draft" {
			t.Fatalf("retry after recovery: %+v, %v", pushed, err)
		}
	}
	if adds != 1 {
		t.Fatalf("ordinary retry created %d upstream drafts after conflict", adds)
	}
}

func TestLegacyPublishFlagsUnresolvedPushMatch(t *testing.T) {
	s, scope := platformDraftFixture(t)
	var item wxopen.OfficialItem
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/add":
			var payload struct{ Articles []wxopen.OfficialArticle }
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			item = wxopen.OfficialItem{MediaID: "lost-response", Update: time.Now().Unix(),
				Content: wxopen.OfficialArticleGroup{Articles: payload.Articles}}
			w.WriteHeader(http.StatusBadGateway)
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(item.Content)
		case "/cgi-bin/draft/batchget":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialPage{Total: 1, Items: []wxopen.OfficialItem{item}})
		default:
			t.Errorf("unexpected call: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(server.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	scope.Recheck = func(context.Context) error { return nil }
	ctx := t.Context()
	draft, err := s.CreatePlatformDraft(ctx, scope, testPushArticles())
	if err != nil {
		t.Fatal(err)
	}
	draft, err = s.PushPlatformDraft(ctx, scope, draft.ID, draft.Revision)
	if err != nil || draft.WechatState != "unknown" {
		t.Fatalf("lost response: %+v, %v", draft, err)
	}
	remote, err := s.GetDraft(ctx, scope.AppID, item.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.StartPublication(publishContext(ctx), scope, PublishInput{MediaID: remote.MediaID, Revision: remote.Revision}); !errors.Is(err, ErrManagedDraft) {
			t.Fatalf("unverified remote draft can publish: %v", err)
		}
		if draft.WechatState == "unknown" {
			draft, err = s.ResolvePlatformPush(ctx, scope, draft.ID, "")
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestPushDoesNotCreateAnotherDraftWhenArticleCountChanges(t *testing.T) {
	s, scope, draft := platformPublishFixture(t, "")
	ctx := t.Context()
	edited, err := s.RemovePlatformArticle(ctx, scope, draft.ID, draft.Articles[1].ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.PushPlatformDraft(ctx, scope, draft.ID, edited.Revision)
	if err != nil || result.WechatState != "conflict" || result.WechatMediaID != draft.WechatMediaID || result.PushedRevision == edited.Revision {
		t.Fatalf("changed article count: %+v, %v", result, err)
	}
}

func TestDeleteLinkedWechatDraft(t *testing.T) {
	s, scope, draft := platformPublishFixture(t, "")
	ctx := t.Context()
	const old = "earlier-media"
	_, err := s.Jobs.db.ExecContext(ctx, "INSERT INTO official_draft_push_link (id,appid,media_id,tenant_id,draft_id) VALUES (?,?,?,?,?)",
		-1, scope.AppID, old, scope.TenantID, draft.ID)
	if err != nil {
		t.Fatal(err)
	}

	var deleted []string
	articles := []wxopen.OfficialArticle{platformWechatArticle(draft.Articles[0]), platformWechatArticle(draft.Articles[1])}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: articles})
		case "/cgi-bin/draft/delete":
			var body struct {
				MediaID string `json:"media_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.MediaID == draft.WechatMediaID && len(deleted) == 0 {
				_, _ = w.Write([]byte(`{"errcode":45009,"errmsg":"quota"}`))
				return
			}
			deleted = append(deleted, body.MediaID)
			_, _ = w.Write([]byte(`{"errcode":0}`))
		case "/cgi-bin/draft/add":
			_, _ = w.Write([]byte(`{"media_id":"replacement"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.Wx = wxopen.NewClient(wxopen.WithBaseURL(server.URL))
	id := draft.WechatMediaID
	version := formatDraft(id, articles).Revision
	other := scope
	other.TenantID++
	if err := s.DeleteDraft(ctx, other, id, version); err == nil {
		t.Fatal("cross-tenant delete succeeded")
	}
	if err := s.DeleteDraft(ctx, scope, id, "stale"); !errors.Is(err, ErrRevision) {
		t.Fatalf("stale delete: %v", err)
	}
	release, err := s.lockDraft(ctx, scope.AppID, localDraftLockKey(draft.ID))
	if err != nil {
		t.Fatal(err)
	}
	err = s.DeleteDraft(ctx, scope, id, version)
	release()
	if !errors.Is(err, ErrDraftBusy) {
		t.Fatalf("concurrent delete: %v", err)
	}
	if err := s.DeleteDraft(ctx, scope, id, version); err == nil {
		t.Fatal("WeChat refused deletion")
	}
	if err := s.DeleteDraft(ctx, scope, old, formatDraft(old, articles).Revision); err != nil {
		t.Fatal(err)
	}
	current, err := s.GetPlatformDraft(ctx, scope, draft.ID)
	if err != nil || current.WechatMediaID != id || current.PushedRevision != draft.Revision {
		t.Fatalf("historical delete changed current draft: %+v, %v", current, err)
	}
	if err := s.DeleteDraft(ctx, scope, id, version); err != nil {
		t.Fatal(err)
	}
	current, err = s.GetPlatformDraft(ctx, scope, draft.ID)
	if err != nil || current.WechatMediaID != "" || current.PushedRevision != "" || current.WechatState != "" ||
		!reflect.DeepEqual(current.Articles, draft.Articles) || !reflect.DeepEqual(deleted, []string{old, id}) {
		t.Fatalf("current delete: %+v, %v, deletes %v", current, err, deleted)
	}
	if _, err := s.PushPlatformDraft(ctx, scope, draft.ID, draft.Revision); !errors.Is(err, ErrRevision) {
		t.Fatalf("old update confirmation allowed new draft creation: %v", err)
	}
	replacement, err := s.PushPlatformDraft(ctx, scope, draft.ID, current.Revision)
	if err != nil || replacement.WechatMediaID != "replacement" || replacement.WechatState != "pushed" {
		t.Fatalf("repush: %+v, %v", replacement, err)
	}
}

func TestDeleteLinkedDraftBlockedDuringPushOrPublish(t *testing.T) {
	s, scope, draft := platformPublishFixture(t, "")
	ctx := t.Context()
	for _, state := range []string{"pushing", "unknown", "publishing", "publish_unknown"} {
		if _, err := s.Jobs.setPushState(ctx, scope, draft.ID, state, "", ""); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteDraft(ctx, scope, draft.WechatMediaID, "version"); !errors.Is(err, ErrDraftBusy) {
			t.Fatalf("%s: %v", state, err)
		}
	}
}
