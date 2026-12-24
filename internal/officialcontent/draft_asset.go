package officialcontent

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	_ "image/jpeg" // Register JPEG decoding for uploaded draft images.
	_ "image/png"  // Register PNG decoding for uploaded draft images.
	"strconv"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/filestorage"
)

const MaxDraftAssetBytes = 10 << 20
const maxDraftAssetPixels = 40_000_000

type DraftAsset struct {
	ID          int64  `json:"id,string"`
	FileID      int64  `json:"-"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

// DraftAsset reads persistent metadata without exposing a signed storage URL.
func (s *Service) DraftAsset(ctx context.Context, scope Scope, id int64) (DraftAsset, error) {
	return s.Jobs.draftAsset(ctx, scope, id)
}

func (s *Service) PrepareDraftAsset(ctx context.Context, scope Scope, req filestorage.Request) (filestorage.Form, error) {
	if err := scope.Recheck(ctx); err != nil {
		return filestorage.Form{}, err
	}
	return s.Storage.Prepare(ctx, req)
}

func (s *Service) ConfirmDraftAsset(ctx context.Context, scope Scope, receipt filestorage.Receipt) (DraftAsset, error) {
	if err := scope.Recheck(ctx); err != nil {
		return DraftAsset{}, err
	}
	file, err := s.Storage.Confirm(ctx, receipt)
	if err != nil {
		return DraftAsset{}, err
	}
	asset, err := draftAssetFromFile(file)
	if err != nil {
		return DraftAsset{}, err
	}
	if err := scope.Recheck(ctx); err != nil {
		return DraftAsset{}, err
	}
	unlock, err := s.lockDraft(ctx, scope.AppID, "asset:"+file.ID)
	if err != nil {
		return DraftAsset{}, err
	}
	defer unlock()
	err = s.Jobs.db.QueryRowContext(ctx, `SELECT id FROM official_draft_asset WHERE tenant_id=? AND appid=? AND file_id=? LIMIT 1`, scope.TenantID, scope.AppID, asset.FileID).Scan(&asset.ID)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.Jobs.insertDraftAsset(ctx, scope, &asset)
	}
	return asset, err
}

func (s *Service) DraftAssetURL(ctx context.Context, scope Scope, id int64, fetch bool) (string, error) {
	asset, err := s.DraftAsset(ctx, scope, id)
	if err != nil {
		return "", err
	}
	if fetch {
		return s.Storage.FetchURL(ctx, asset.FileID)
	}
	return s.Storage.PreviewURL(ctx, asset.FileID)
}

// Sign only the covers of one draft. A missing original must not block editing the text.
func (s *Service) CoverFetchURLs(ctx context.Context, scope Scope, draft PlatformDraft) map[string]string {
	urls := make(map[string]string)
	for _, article := range draft.Articles {
		if draft.SavedArticleID != "" && article.ID != draft.SavedArticleID {
			continue
		}
		key := article.CoverAssetID
		if key == "" || urls[key] != "" {
			continue
		}
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		if address, err := s.DraftAssetURL(ctx, scope, id, true); err == nil {
			urls[key] = address
		}
	}
	return urls
}

func (s *Service) ReadDraftAsset(ctx context.Context, scope Scope, id int64) ([]byte, string, error) {
	asset, err := s.DraftAsset(ctx, scope, id)
	if err != nil {
		return nil, "", err
	}
	data, err := s.Storage.ReadObject(ctx, asset.FileID, asset.Size)
	if err != nil {
		return nil, "", err
	}
	if kind, err := draftAssetType(data); err != nil || int64(len(data)) != asset.Size || kind != asset.ContentType {
		return nil, "", filestorage.ErrObjectUnavailable
	}
	return data, asset.ContentType, nil
}

func draftAssetType(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxDraftAssetBytes {
		return "", InputError("请选择大小不超过 10 MB 的图片")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "png" && format != "jpeg" {
		return "", InputError("请选择有效的 JPG 或 PNG 图片")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > maxDraftAssetPixels/config.Height {
		return "", InputError("图片像素最多为 4000 万")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", InputError("请选择有效的 JPG 或 PNG 图片")
	}
	return "image/" + format, nil
}

func (r *Repository) draftAsset(ctx context.Context, scope Scope, id int64) (DraftAsset, error) {
	var asset DraftAsset
	err := r.db.QueryRowContext(ctx, `SELECT id,file_id,content_type,byte_size FROM official_draft_asset
		WHERE id=? AND tenant_id=? AND appid=?`, id, scope.TenantID, scope.AppID).
		Scan(&asset.ID, &asset.FileID, &asset.ContentType, &asset.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return DraftAsset{}, ErrNotFound
	}
	return asset, err
}

func (r *Repository) insertDraftAsset(ctx context.Context, scope Scope, asset *DraftAsset) error {
	return r.insertDraftAssetWith(ctx, r.db, scope, asset)
}

type draftAssetWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (r *Repository) insertDraftAssetWith(ctx context.Context, writer draftAssetWriter, scope Scope, asset *DraftAsset) error {
	return r.ids.Insert(ctx, "official_draft_asset", func(id int64) error {
		asset.ID = id
		_, err := writer.ExecContext(ctx, `INSERT INTO official_draft_asset
			(id,tenant_id,appid,file_id,content_type,byte_size) VALUES (?,?,?,?,?,?)`,
			id, scope.TenantID, scope.AppID, asset.FileID, asset.ContentType, asset.Size)
		return err
	})
}

func draftAssetFromFile(file filestorage.File) (DraftAsset, error) {
	id, err := strconv.ParseInt(file.ID, 10, 64)
	if err != nil || id <= 0 || file.Size <= 0 || file.Size > MaxDraftAssetBytes || file.ContentType != "image/png" && file.ContentType != "image/jpeg" {
		return DraftAsset{}, filestorage.ErrObjectUnavailable
	}
	return DraftAsset{FileID: id, ContentType: file.ContentType, Size: file.Size}, nil
}
