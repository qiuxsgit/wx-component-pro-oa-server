package officialcontent

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type PlatformArticle struct {
	ArticleRevision    string `json:"article_revision,omitempty"`
	ID                 string `json:"id,omitempty"`
	Title              string `json:"title,omitempty"`
	Author             string `json:"author,omitempty"`
	Digest             string `json:"digest,omitempty"`
	Content            string `json:"content,omitempty"`
	ContentSourceURL   string `json:"content_source_url,omitempty"`
	ThumbMediaID       string `json:"thumb_media_id,omitempty"`
	ArticleURL         string `json:"article_url,omitempty"`
	ImageHint          string `json:"image_hint,omitempty"`
	CoverAssetID       string `json:"cover_asset_id,omitempty"`
	ArticleType        string `json:"article_type,omitempty"`
	NeedOpenComment    int    `json:"need_open_comment,omitempty"`
	OnlyFansCanComment int    `json:"only_fans_can_comment,omitempty"`
}

type PlatformDraft struct {
	SavedArticleID  string            `json:"saved_article_id,omitempty"`
	ID              int64             `json:"id,string"`
	Revision        string            `json:"revision"`
	Articles        []PlatformArticle `json:"articles"`
	UpdatedAt       int64             `json:"updated_at"`
	PushedRevision  string            `json:"pushed_revision,omitempty"`
	LastPushedAt    int64             `json:"last_pushed_at,omitempty"`
	WechatMediaID   string            `json:"wechat_media_id,omitempty"`
	WechatState     string            `json:"wechat_state,omitempty"`
	PublishJobID    int64             `json:"publish_job_id,string,omitempty"`
	Locked          bool              `json:"locked,omitempty"`
	PushError       string            `json:"push_error,omitempty"`
	FailedArticleID string            `json:"failed_article_id,omitempty"`

	version        int64
	pushedVersion  int64
	wechatRevision string
}

// Earlier versions only wrote the platform media ID after successful readback.
const currentWechatMedia = `CASE WHEN wechat_media_id='' AND wechat_state IN ('conflict','unknown','unconfirmed','pushing')
	THEN COALESCE((SELECT media_id FROM official_draft_push p
		WHERE p.draft_id=official_platform_draft.id AND p.tenant_id=official_platform_draft.tenant_id AND p.appid=official_platform_draft.appid
		ORDER BY p.started_at DESC,p.id DESC LIMIT 1),'') ELSE wechat_media_id END`

const platformDraftColumns = "id, version, articles, updated_at, pushed_version, pushed_at, " + currentWechatMedia + ", wechat_revision, wechat_state, publish_job_id, locked,push_error,failed_article_id"

func scanPlatformDraft(row jobScanner) (PlatformDraft, error) {
	var draft PlatformDraft
	var raw []byte
	var updated time.Time
	var pushed sql.NullTime
	err := row.Scan(&draft.ID, &draft.version, &raw, &updated, &draft.pushedVersion, &pushed,
		&draft.WechatMediaID, &draft.wechatRevision, &draft.WechatState, &draft.PublishJobID, &draft.Locked, &draft.PushError, &draft.FailedArticleID)
	if errors.Is(err, sql.ErrNoRows) {
		return draft, ErrNotFound
	}
	if err != nil {
		return draft, err
	}
	draft.Revision = strconv.FormatInt(draft.version, 10)
	draft.UpdatedAt = updated.Unix()
	if draft.pushedVersion != 0 {
		draft.PushedRevision = strconv.FormatInt(draft.pushedVersion, 10)
	}
	if pushed.Valid {
		draft.LastPushedAt = pushed.Time.Unix()
	}
	if err := json.Unmarshal(raw, &draft.Articles); err != nil {
		return draft, err
	}
	for i := range draft.Articles {
		draft.Articles[i].ArticleRevision = draft.Articles[i].revision()
	}
	return draft, nil
}

// Unplanned legacy drafts retain their original tenant and app scope. Once
// assigned, an old generation must not reappear as an unplanned draft.
const draftBindingFilter = " AND NOT EXISTS (SELECT 1 FROM official_content_plan cp WHERE cp.draft_id=official_platform_draft.id AND cp.ownership_binding<>?)"

func (r *Repository) platformDraft(ctx context.Context, scope Scope, id int64) (PlatformDraft, error) {
	return scanPlatformDraft(r.db.QueryRowContext(ctx, "SELECT "+platformDraftColumns+
		" FROM official_platform_draft WHERE tenant_id=? AND appid=? AND id=?"+draftBindingFilter, scope.TenantID, scope.AppID, id, provider.Current(ctx).Binding))
}

// ReadPlatformDraft returns the stored version without reconciling expired push attempts.
func (s *Service) ReadPlatformDraft(ctx context.Context, scope Scope, id int64) (PlatformDraft, error) {
	return s.Jobs.platformDraft(ctx, scope, id)
}

func (s *Service) GetPlatformDraft(ctx context.Context, scope Scope, id int64) (PlatformDraft, error) {
	draft, err := s.ReadPlatformDraft(ctx, scope, id)
	if err != nil {
		return draft, err
	}
	if draft.WechatState == "pushing" {
		attempt, err := s.Jobs.latestPlatformPush(ctx, scope, id)
		if err != nil {
			return draft, err
		}
		if time.Since(attempt.StartedAt) > platformPushTimeout+8*time.Second {
			_, err := s.Jobs.db.ExecContext(ctx, `UPDATE official_platform_draft SET wechat_state='unknown',
				push_error='推送结果待核对，请先查看微信草稿'
				WHERE tenant_id=? AND appid=? AND id=? AND wechat_state='pushing' AND ?=(
					SELECT id FROM official_draft_push WHERE tenant_id=? AND appid=? AND draft_id=?
					ORDER BY started_at DESC,id DESC LIMIT 1)`,
				scope.TenantID, scope.AppID, id, attempt.ID, scope.TenantID, scope.AppID, id)
			if err != nil {
				return draft, err
			}
			return s.Jobs.platformDraft(ctx, scope, id)
		}
	}
	if draft.Locked && draft.PublishJobID != 0 {
		job, err := s.Jobs.get(ctx, scope, draft.PublishJobID)
		if err != nil {
			return draft, err
		}
		if job.PlatformRevision == draft.Revision && len(job.Articles) == len(draft.Articles) {
			for i := range draft.Articles {
				draft.Articles[i].ArticleURL = articleText(job.Articles[i], "article_url")
			}
		}
	}
	return draft, nil
}

func (s *Service) ListPlatformDrafts(ctx context.Context, scope Scope, offset, limit int, query ...string) ([]PlatformDraft, int, error) {
	predicate := " FROM official_platform_draft WHERE tenant_id=? AND appid=?" + draftBindingFilter
	args := []any{scope.TenantID, scope.AppID, provider.Current(ctx).Binding}
	if len(query) > 0 && strings.TrimSpace(query[0]) != "" {
		predicate += ` AND JSON_SEARCH(articles,'one',?,'!','$[*].title') IS NOT NULL`
		term := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.TrimSpace(query[0]))
		args = append(args, "%"+term+"%")
	}
	var total int
	if err := s.Jobs.db.QueryRowContext(ctx, "SELECT COUNT(*)"+predicate, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Jobs.db.QueryContext(ctx, "SELECT "+platformDraftColumns+predicate+
		" ORDER BY updated_at DESC,id DESC LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close() //nolint:errcheck // Rows.Err reports iteration errors.
	items := make([]PlatformDraft, 0, limit)
	for rows.Next() {
		draft, err := scanPlatformDraft(rows)
		if err != nil {
			return nil, 0, err
		}
		for i := range draft.Articles {
			draft.Articles[i].Content = ""
		}
		items = append(items, draft)
	}
	return items, total, rows.Err()
}

func (s *Service) preparePlatformArticle(ctx context.Context, scope Scope, article *PlatformArticle, assets map[int64]bool) error {
	if article.ArticleType != "" && article.ArticleType != "news" {
		return InputError("平台草稿仅支持普通图文，请在微信草稿箱查看其他类型")
	}
	if len(article.Content) > 1<<20 || len(article.Title) > 1024 || len(article.Author) > 256 ||
		len(article.Digest) > 8192 || len(article.ContentSourceURL) > 4096 || len(article.ImageHint) > 2400 {
		return InputError("图文内容超出平台草稿长度限制")
	}
	var ids []int64
	if article.Content != "" {
		if err := validateCards(article.Content, true); err != nil {
			return err
		}
		article.Content = sanitizePlatformContent(article.Content)
		ids = platformContentAssetIDs(article.Content)
	}
	if article.CoverAssetID != "" {
		id, err := strconv.ParseInt(article.CoverAssetID, 10, 64)
		if err != nil || id <= 0 {
			return InputError("请选择有效的封面图片")
		}
		ids = append(ids, id)
		article.ThumbMediaID = ""
	}
	for _, id := range ids {
		if !assets[id] {
			if _, err := s.DraftAsset(ctx, scope, id); err != nil {
				return err
			}
			assets[id] = true
		}
	}
	return nil
}

func (s *Service) CreatePlatformDraft(ctx context.Context, scope Scope, articles []PlatformArticle) (PlatformDraft, error) {
	id, err := s.insertPlatformDraft(ctx, s.Jobs.db, scope, articles)
	if err != nil {
		return PlatformDraft{}, err
	}
	return s.GetPlatformDraft(ctx, scope, id)
}

func (s *Service) insertPlatformDraft(ctx context.Context, w draftAssetWriter, scope Scope, articles []PlatformArticle) (int64, error) {
	return s.insertWithMeta(ctx, w, scope, articles, nil)
}

func (s *Service) insertWithMeta(ctx context.Context, w draftAssetWriter, scope Scope, articles []PlatformArticle, source map[string]libraryMeta) (int64, error) {
	if len(articles) < 1 || len(articles) > 8 {
		return 0, InputError("每组草稿可保存 1 至 8 篇文章")
	}
	articles = slices.Clone(articles)
	meta := map[string]libraryMeta{}
	now := time.Now().Unix()
	assets := make(map[int64]bool)
	for i := range articles {
		article := &articles[i]
		old := source[article.ID]
		article.ID = rand.Text()
		meta[article.ID] = libraryMeta{Category: old.Category, Tags: old.Tags, Edited: now}
		article.ArticleRevision, article.ArticleURL = "", ""
		if err := s.preparePlatformArticle(ctx, scope, article, assets); err != nil {
			return 0, err
		}
	}
	raw, err := json.Marshal(articles)
	if err != nil {
		return 0, err
	}
	library, err := json.Marshal(meta)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.Jobs.ids.Insert(ctx, "official_platform_draft", func(next int64) error {
		id = next
		_, err := w.ExecContext(ctx, "INSERT INTO official_platform_draft (id,tenant_id,appid,articles,library_meta) VALUES (?,?,?,?,?)",
			id, scope.TenantID, scope.AppID, raw, library)
		return err
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func platformPublishing(state string) bool {
	return state == "publishing" || state == "publish_unknown"
}

func (s *Service) CopyPlatformDraft(ctx context.Context, scope Scope, id int64, selected []string) (PlatformDraft, error) {
	source, err := s.GetPlatformDraft(ctx, scope, id)
	if err != nil {
		return source, err
	}
	articles := make([]PlatformArticle, 0, len(source.Articles))
	for _, article := range source.Articles {
		if slices.Contains(selected, article.ID) {
			articles = append(articles, article)
		}
	}
	if len(articles) != len(selected) {
		return PlatformDraft{}, InputError("请选择当前草稿中的文章")
	}
	meta, err := readLibraryMeta(ctx, s.Jobs.db, scope, id)
	if err != nil {
		return PlatformDraft{}, err
	}
	copyID, err := s.insertWithMeta(ctx, s.Jobs.db, scope, articles, meta)
	if err != nil {
		return PlatformDraft{}, err
	}
	return s.GetPlatformDraft(ctx, scope, copyID)
}

func (s *Service) ImportPlatformDraft(ctx context.Context, scope Scope, mediaID, version string, selected []int) (PlatformDraft, error) {
	source, err := s.GetDraft(ctx, scope.AppID, mediaID)
	if err != nil {
		return PlatformDraft{}, err
	}
	if version == "" || source.Revision != version {
		return PlatformDraft{}, ErrRevision
	}
	articles := make([]PlatformArticle, 0, len(source.Articles))
	for i, article := range source.Articles {
		if !slices.Contains(selected, i) {
			continue
		}
		raw, err := json.Marshal(article)
		if err != nil {
			return PlatformDraft{}, err
		}
		var item PlatformArticle
		if err := json.Unmarshal(raw, &item); err != nil {
			return PlatformDraft{}, err
		}
		if canonicalWechatBody(item.Content) != canonicalWechatBody(sanitizePlatformContent(item.Content)) {
			return PlatformDraft{}, InputError("所选微信文章包含平台草稿暂不支持的正文格式，请在微信草稿箱查看原稿")
		}
		articles = append(articles, item)
	}
	if len(articles) != len(selected) {
		return PlatformDraft{}, InputError("请选择当前微信草稿中的文章")
	}
	return s.CreatePlatformDraft(ctx, scope, articles)
}
