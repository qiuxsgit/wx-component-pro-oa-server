package officialcontent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

// Only persisted fields identify a version. Published links are filled at read time.
func (a PlatformArticle) revision() string {
	a.ArticleRevision, a.ArticleURL = "", ""
	return revision(a)
}

// PlatformArticleInput distinguishes omitted fields from explicit "" and 0.
type PlatformArticleInput map[string]json.RawMessage

var platformArticleFields = []string{
	"title", "author", "digest", "content", "content_source_url", "cover_asset_id",
	"thumb_media_id", "image_hint", "need_open_comment", "only_fans_can_comment", "article_type",
}

func (input PlatformArticleInput) decode() (PlatformArticle, error) {
	var a PlatformArticle
	if input == nil {
		return a, InputError("请提交一篇文章，旧版编辑器请保留输入后刷新")
	}
	for key, raw := range input {
		if !slices.Contains(platformArticleFields, key) || string(raw) == "null" {
			return a, InputError("请仅提交当前文章的可编辑字段")
		}
	}
	data, err := json.Marshal(input)
	if err != nil || json.Unmarshal(data, &a) != nil || a.NeedOpenComment < 0 || a.NeedOpenComment > 1 || a.OnlyFansCanComment < 0 || a.OnlyFansCanComment > 1 {
		return a, InputError("文章字段格式无效")
	}
	return a, nil
}

func (s *Service) CreatePlatformArticle(ctx context.Context, scope Scope, input PlatformArticleInput) (PlatformDraft, error) {
	a, err := input.decode()
	if err != nil {
		return PlatformDraft{}, err
	}
	draft, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{a})
	if err == nil {
		draft.SavedArticleID = draft.Articles[0].ID
	}
	return draft, err
}

func (s *Service) AddPlatformArticle(ctx context.Context, scope Scope, id int64, version, beforeID string, input PlatformArticleInput) (PlatformDraft, error) {
	a, err := input.decode()
	if err != nil {
		return PlatformDraft{}, err
	}
	if err := s.preparePlatformArticle(ctx, scope, &a, make(map[int64]bool)); err != nil {
		return PlatformDraft{}, err
	}
	a.ID = rand.Text()
	return s.Jobs.editPlatformArticle(ctx, scope, id, platformEdit{revision: version, beforeID: beforeID, add: &a})
}

func (s *Service) UpdatePlatformArticle(ctx context.Context, scope Scope, id int64, articleID, version string, input PlatformArticleInput) (PlatformDraft, error) {
	patch, err := s.prepareArticlePatch(ctx, scope, input)
	if err != nil {
		return PlatformDraft{}, err
	}
	return s.Jobs.editPlatformArticle(ctx, scope, id, platformEdit{revision: version, articleID: articleID, patch: patch})
}

// Validate only submitted content and asset IDs before taking the row lock.
func (s *Service) prepareArticlePatch(ctx context.Context, scope Scope, input PlatformArticleInput) ([]byte, error) {
	a, err := input.decode()
	if err != nil {
		return nil, err
	}
	if err := s.preparePlatformArticle(ctx, scope, &a, make(map[int64]bool)); err != nil {
		return nil, err
	}
	fields := maps.Clone(input)
	if _, ok := fields["content"]; ok {
		fields["content"], _ = json.Marshal(a.Content)
	}
	if a.CoverAssetID != "" {
		fields["thumb_media_id"] = json.RawMessage(`""`)
	} else if a.ThumbMediaID != "" {
		fields["cover_asset_id"] = json.RawMessage(`""`)
	}
	return json.Marshal(fields)
}

func (s *Service) RemovePlatformArticle(ctx context.Context, scope Scope, id int64, articleID, version string) (PlatformDraft, error) {
	return s.Jobs.editPlatformArticle(ctx, scope, id, platformEdit{revision: version, articleID: articleID})
}

type platformEdit struct {
	revision  string
	articleID string
	beforeID  string
	add       *PlatformArticle
	patch     []byte
}

func (d PlatformDraft) articleIndex(id string) int {
	return slices.IndexFunc(d.Articles, func(a PlatformArticle) bool { return a.ID == id })
}

// A structural edit checks the group's version. A patch checks only its target.
func (e platformEdit) apply(d *PlatformDraft) (int, error) {
	if d.Locked {
		return -1, ErrDraftBusy
	}
	if e.patch == nil && e.revision != d.Revision {
		return -1, ErrRevision
	}
	if e.add != nil {
		if len(d.Articles) >= 8 {
			return -1, InputError("每组草稿最多保存 8 篇文章")
		}
		i := len(d.Articles)
		if e.beforeID != "" {
			i = d.articleIndex(e.beforeID)
			if i < 0 {
				return -1, ErrNotFound
			}
		}
		d.Articles = slices.Insert(d.Articles, i, *e.add)
		d.SavedArticleID = e.add.ID
		return i, nil
	}
	i := d.articleIndex(e.articleID)
	if i < 0 || e.articleID == "" {
		return -1, ErrNotFound
	}
	if e.patch == nil {
		if len(d.Articles) == 1 {
			return -1, InputError("每组草稿至少保留一篇文章")
		}
		d.Articles = slices.Delete(d.Articles, i, i+1)
		return i, nil
	}
	a := d.Articles[i]
	if e.revision == "" || e.revision != a.ArticleRevision {
		return -1, fmt.Errorf("第 %d 篇「%s」%w", i+1, a.Title, ErrRevision)
	}
	if err := json.Unmarshal(e.patch, &a); err != nil {
		return -1, err
	}
	d.SavedArticleID = a.ID
	if a == d.Articles[i] {
		return -1, nil
	}
	a.ArticleRevision = a.revision()
	d.Articles[i] = a
	return i, nil
}

func (r *Repository) editPlatformArticle(ctx context.Context, scope Scope, id int64, edit platformEdit) (PlatformDraft, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return PlatformDraft{}, err
	}
	defer tx.Rollback() //nolint:errcheck // No-op after commit.
	const where = " WHERE tenant_id=? AND appid=? AND id=?"
	const read = "SELECT " + platformDraftColumns + " FROM official_platform_draft" + where + draftBindingFilter + " FOR UPDATE"
	draft, err := scanPlatformDraft(tx.QueryRowContext(ctx, read, scope.TenantID, scope.AppID, id, provider.Current(ctx).Binding))
	if err != nil {
		return draft, err
	}
	i, err := edit.apply(&draft)
	if err != nil || i < 0 {
		return draft, err
	}
	expression := "JSON_REMOVE(articles, ?)"
	args := []any{"$[" + strconv.Itoa(i) + "]"}
	if edit.add != nil || edit.patch != nil {
		article := draft.Articles[i]
		article.ArticleRevision = ""
		data, err := json.Marshal(article)
		if err != nil {
			return PlatformDraft{}, err
		}
		args = append(args, string(data))
		expression = "JSON_SET(articles, ?, CAST(? AS JSON))"
		if edit.add != nil {
			expression = "JSON_ARRAY_INSERT(articles, ?, CAST(? AS JSON))"
		}
	}
	meta, err := readLibraryMeta(ctx, tx, scope, id)
	if err != nil {
		return PlatformDraft{}, err
	}
	for _, article := range draft.Articles {
		m := meta[article.ID]
		if m.Edited == 0 {
			m.Edited = draft.UpdatedAt
		}
		if article.ID == draft.SavedArticleID {
			m.Edited = time.Now().Unix()
		}
		meta[article.ID] = m
	}
	if edit.patch == nil && edit.add == nil {
		delete(meta, edit.articleID)
	}
	metaRaw, err := json.Marshal(meta)
	if err != nil {
		return PlatformDraft{}, err
	}
	args = append(args, string(metaRaw), scope.TenantID, scope.AppID, id)
	_, err = tx.ExecContext(ctx, "UPDATE official_platform_draft SET articles="+expression+", library_meta=?, version=version+1, updated_at=CURRENT_TIMESTAMP(3)"+where, args...)
	if err != nil {
		return PlatformDraft{}, err
	}
	saved, err := scanPlatformDraft(tx.QueryRowContext(ctx, read, scope.TenantID, scope.AppID, id, provider.Current(ctx).Binding))
	if err != nil {
		return PlatformDraft{}, err
	}
	saved.SavedArticleID = draft.SavedArticleID
	return saved, tx.Commit()
}
