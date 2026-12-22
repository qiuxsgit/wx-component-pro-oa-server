package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func platformPublishFixture(t *testing.T, outcome string) (*Service, Scope, PlatformDraft) {
	t.Helper()
	s, scope := platformDraftFixture(t)
	var remote []wxopen.OfficialArticle
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/add":
			var body struct{ Articles []wxopen.OfficialArticle }
			_ = json.NewDecoder(r.Body).Decode(&body)
			remote = body.Articles
			_, _ = w.Write([]byte(`{"media_id":"published-test-media"}`))
		case "/cgi-bin/draft/get":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: remote})
		case "/cgi-bin/freepublish/submit":
			_, _ = w.Write([]byte(`{"publish_id":"900813"}`))
		case "/cgi-bin/freepublish/get":
			_, _ = w.Write([]byte(outcome))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(server.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	scope.Recheck = func(_ context.Context) error { return nil }
	draft, err := s.CreatePlatformDraft(t.Context(), scope, testPushArticles())
	if err != nil {
		t.Fatal(err)
	}
	draft, err = s.PushPlatformDraft(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil || draft.WechatState != "pushed" {
		t.Fatalf("push: %+v, %v", draft, err)
	}
	return s, scope, draft
}

func publishContext(ctx context.Context) context.Context {
	return provider.WithAccess(ctx, provider.Access{UserID: 2, Permissions: []string{"oa.publish"}, Verified: true, FuncIDs: []int{7, 11}})
}
func submitWechatFixture(t *testing.T, s *Service, scope Scope, draft PlatformDraft) (PublishJob, error) {
	t.Helper()
	remote, err := s.GetDraft(t.Context(), scope.AppID, draft.WechatMediaID)
	if err != nil {
		t.Fatal(err)
	}
	return s.StartPublication(publishContext(t.Context()), scope, PublishInput{Mode: "publish", MediaID: remote.MediaID, Revision: remote.Revision})
}
func TestStalePushedVersionNeedsConfirmation(t *testing.T) {
	s, scope, draft := platformPublishFixture(t, `{"publish_status":0}`)
	draft.Articles[0].Title = "尚未推送"
	if _, err := s.UpdatePlatformDraft(t.Context(), scope, draft.ID, draft.Revision, draft.Articles); err != nil {
		t.Fatal(err)
	}
	if _, err := submitWechatFixture(t, s, scope, draft); err == nil {
		t.Fatal("submitted without version confirmation")
	}
}

func TestPlatformDraftPublicationLocksOnVerifiedResult(t *testing.T) {
	s, scope, draft := platformPublishFixture(t, `{"publish_status":0,"article_id":"article-1","article_detail":{"item":[{"idx":1,"article_url":"https://mp.weixin.qq.com/s/example"}]}}`)
	ctx := t.Context()
	job, err := submitWechatFixture(t, s, scope, draft)
	if err != nil || job.Status != "succeeded" || job.PlatformDraftID != draft.ID {
		t.Fatalf("publish: %+v, %v", job, err)
	}
	locked, err := s.GetPlatformDraft(ctx, scope, draft.ID)
	if err != nil || !locked.Locked || locked.WechatState != "published" || locked.PublishJobID != job.ID {
		t.Fatalf("platform state: %+v, %v", locked, err)
	}
	if locked.Articles[0].ArticleURL != "https://mp.weixin.qq.com/s/example" || locked.Articles[1].ArticleURL != "" {
		t.Fatalf("public links did not match article order: %+v", locked.Articles)
	}
	if _, err := s.UpdatePlatformDraft(ctx, scope, draft.ID, draft.Revision, draft.Articles); !errors.Is(err, ErrDraftBusy) {
		t.Fatalf("published draft written: %v", err)
	}
	repeat, err := submitWechatFixture(t, s, scope, draft)
	if err != nil || repeat.ID != job.ID {
		t.Fatalf("repeat did not return the original job: %+v, %v", repeat, err)
	}
}

func TestMissingWechatDraftRequiresPublicationReview(t *testing.T) {
	s, scope, draft := platformPublishFixture(t, "")
	remote, err := s.GetDraft(t.Context(), scope.AppID, draft.WechatMediaID)
	if err != nil {
		t.Fatal(err)
	}
	publishedAt := draft.LastPushedAt - 3600
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/get":
			_, _ = w.Write([]byte(`{"errcode":40007,"errmsg":"invalid media id"}`))
		case "/cgi-bin/freepublish/batchget":
			_ = json.NewEncoder(w).Encode(wxopen.OfficialPage{Total: 1, Items: []wxopen.OfficialItem{
				{ArticleID: "published-elsewhere", Update: publishedAt},
			}})
		case "/cgi-bin/freepublish/getarticle":
			articles := make([]wxopen.OfficialArticle, len(draft.Articles))
			for i, article := range draft.Articles {
				articles[i] = platformWechatArticle(article)
				delete(articles[i], "digest")
				articles[i]["url"], _ = json.Marshal("https://mp.weixin.qq.com/s/example")
			}
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: articles})
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.Wx = wxopen.NewClient(wxopen.WithBaseURL(server.URL))
	ctx := t.Context()
	job, err := s.StartPublication(publishContext(ctx), scope, PublishInput{MediaID: remote.MediaID, Revision: remote.Revision})
	if err != nil || job.Status != "unknown" || job.PublishID != "" {
		t.Fatalf("missing upstream draft: %+v, %v", job, err)
	}
	pending, err := s.GetPlatformDraft(ctx, scope, draft.ID)
	if err != nil || pending.Locked || pending.WechatState != "publish_unknown" {
		t.Fatalf("invalid state while waiting for review: %+v, %v", pending, err)
	}
	if _, err := s.ConfirmPlatformPublish(ctx, scope, job.ID, "published-elsewhere"); err == nil {
		t.Fatal("an older publication falsely confirmed the new task")
	}
	publishedAt = time.Now().Unix()
	_, err = s.ConfirmPlatformPublish(ctx, scope, job.ID, "published-elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	locked, err := s.GetPlatformDraft(ctx, scope, draft.ID)
	if err != nil || !locked.Locked || locked.Articles[0].ArticleURL == "" {
		t.Fatalf("review did not lock original with public link: %+v, %v", locked, err)
	}
}

func TestPublishEarlyCallbackAndPartialPublication(t *testing.T) {
	s, scope, draft := platformPublishFixture(t, "")
	message := &callback.Message{AuthorizerAppid: scope.AppID, Raw: []byte(`<xml><PublishEventInfo>
		<publish_id>early-1</publish_id><publish_status>3</publish_status>
		<article_detail><item><idx>1</idx><article_url>https://mp.weixin.qq.com/s/partial</article_url></item></article_detail>
		<fail_idx>2</fail_idx></PublishEventInfo></xml>`)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/draft/get":
			articles := make([]wxopen.OfficialArticle, len(draft.Articles))
			for i, article := range draft.Articles {
				articles[i] = platformWechatArticle(article)
			}
			_ = json.NewEncoder(w).Encode(wxopen.OfficialArticleGroup{Articles: articles})
		case "/cgi-bin/freepublish/submit":
			if err := s.Handle(r.Context(), message); err != nil {
				t.Error(err)
			}
			_, _ = w.Write([]byte(`{"publish_id":"early-1"}`))
		case "/cgi-bin/freepublish/get":
			_, _ = w.Write([]byte(`{"publish_id":"early-1","publish_status":3,"fail_idx":[2],
				"article_detail":{"item":[{"idx":1,"article_url":"https://mp.weixin.qq.com/s/partial"}]}}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.Wx = wxopen.NewClient(wxopen.WithBaseURL(server.URL))
	job, err := submitWechatFixture(t, s, scope, draft)
	if err != nil || job.Status != "failed" || len(job.Failed) != 1 || job.Failed[0] != 2 {
		t.Fatalf("partial result: %+v, %v", job, err)
	}
	if err := s.Handle(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	locked, err := s.GetPlatformDraft(t.Context(), scope, draft.ID)
	if err != nil || !locked.Locked || locked.Articles[0].ArticleURL == "" {
		t.Fatalf("partial publish did not lock original: %+v, %v", locked, err)
	}
}
