package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
)

type PlatformDraftChanges struct {
	Revision string                  `json:"revision"`
	Articles []PlatformArticleChange `json:"articles"`
}

type PlatformArticleChange struct {
	ID      string                `json:"id"`
	Title   string                `json:"title"`
	Status  string                `json:"status"`
	Changes []PlatformFieldChange `json:"changes"`
}

type PlatformFieldChange struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func (s *Service) PlatformDraftChanges(ctx context.Context, scope Scope, id int64, version string) (PlatformDraftChanges, error) {
	draft, err := s.Jobs.platformDraft(ctx, scope, id)
	if err != nil {
		return PlatformDraftChanges{}, err
	}
	if draft.Revision != version {
		return PlatformDraftChanges{}, ErrRevision
	}
	var previous []PlatformArticle
	if draft.pushedVersion != 0 {
		var raw []byte
		err := s.Jobs.db.QueryRowContext(ctx, `SELECT platform_articles FROM official_draft_push
			WHERE tenant_id=? AND appid=? AND draft_id=? AND draft_version=? AND state='pushed'
			ORDER BY started_at DESC,id DESC LIMIT 1`, scope.TenantID, scope.AppID, id, draft.pushedVersion).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return PlatformDraftChanges{}, err
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &previous); err != nil {
				return PlatformDraftChanges{}, err
			}
		}
	}
	return draft.changes(previous), nil
}

func (d PlatformDraft) changes(previous []PlatformArticle) PlatformDraftChanges {
	result := PlatformDraftChanges{Revision: d.Revision}
	old := PlatformDraft{Articles: previous}
	for _, a := range d.Articles {
		item := PlatformArticleChange{ID: a.ID, Title: a.Title, Status: "added", Changes: []PlatformFieldChange{}}
		if i := old.articleIndex(a.ID); i >= 0 {
			before, after := previous[i].fields(), a.fields()
			item.Status = "unchanged"
			for _, field := range platformArticleFields {
				if before[field] != after[field] {
					item.Status = "changed"
					item.Changes = append(item.Changes, PlatformFieldChange{Field: field, Before: before[field], After: after[field]})
				}
			}
		} else if len(previous) == 0 && (d.PushedRevision != "" || d.WechatMediaID != "") {
			// Older attempts only stored converted WeChat articles, without stable IDs.
			item.Status = "unknown"
		}
		result.Articles = append(result.Articles, item)
	}
	for _, a := range previous {
		if d.articleIndex(a.ID) < 0 {
			result.Articles = append(result.Articles, PlatformArticleChange{ID: a.ID, Title: a.Title, Status: "removed", Changes: []PlatformFieldChange{}})
		}
	}
	return result
}

func (a PlatformArticle) fields() map[string]string {
	return map[string]string{
		"title": a.Title, "author": a.Author, "digest": a.Digest, "content": a.Content, "content_source_url": a.ContentSourceURL,
		"cover_asset_id": a.CoverAssetID, "thumb_media_id": a.ThumbMediaID, "image_hint": a.ImageHint, "article_type": a.ArticleType,
		"need_open_comment": strconv.Itoa(a.NeedOpenComment), "only_fans_can_comment": strconv.Itoa(a.OnlyFansCanComment),
	}
}
