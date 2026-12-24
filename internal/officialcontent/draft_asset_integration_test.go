//go:build integration

package officialcontent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/filestorage"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestDraftAssetRoundTripAndScope(t *testing.T) {
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	const fileID = int64(9007199254740993)
	var reads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/object":
			reads++
			_, _ = w.Write(imageBytes.Bytes())
		default:
			t.Errorf("unexpected object call %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	client, err := storageClient(t, srv.URL, int64(imageBytes.Len()))
	if err != nil {
		t.Fatal(err)
	}
	db := testdb.Open(t)
	scope := Scope{TenantID: 975511, AppID: "wxasset",
		Recheck: func(context.Context) error { return nil }}
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_draft_asset WHERE tenant_id=? AND appid=?", scope.TenantID, scope.AppID)
	})
	svc := New(Deps{
		Jobs:    NewRepository(db, testdb.IDGen(t, db, "official_draft_asset")),
		Storage: client, Cache: cache.NewLocal(),
	})
	receipt := filestorage.Receipt{Ticket: "receipt", Key: "original"}
	asset, err := svc.ConfirmDraftAsset(t.Context(), scope, receipt)
	if err != nil || asset.ID <= 0 || asset.FileID != fileID {
		t.Fatalf("upload=%+v err=%v", asset, err)
	}
	wrongTenant, wrongApp := scope, scope
	wrongTenant.TenantID++
	wrongApp.AppID = "wxother"
	for _, denied := range []Scope{wrongTenant, wrongApp} {
		if _, err := svc.DraftAssetURL(t.Context(), denied, asset.ID, true); !errors.Is(err, ErrNotFound) {
			t.Fatal("cross-account direct URL issued", err)
		}
		if _, _, err := svc.ReadDraftAsset(t.Context(), denied, asset.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("wrong scope got %v", err)
		}
	}
	url, err := svc.DraftAssetURL(t.Context(), scope, asset.ID, true)
	if err != nil || url != srv.URL+"/object" {
		t.Fatal("no direct object address", err)
	}
	id := strconv.FormatInt(asset.ID, 10)
	draft := PlatformDraft{Articles: []PlatformArticle{{CoverAssetID: id}, {CoverAssetID: id}, {CoverAssetID: ""}}}
	urls := svc.CoverFetchURLs(t.Context(), scope, draft)
	if len(urls) != 1 || urls[id] != url {
		t.Fatal("draft detail missing cover address")
	}
	if len(svc.CoverFetchURLs(t.Context(), wrongApp, draft)) != 0 {
		t.Fatal("cross-account cover link")
	}
	if reads != 0 {
		t.Fatalf("denied caller initiated %d reads", reads)
	}
	data, typ, err := svc.ReadDraftAsset(t.Context(), scope, asset.ID)
	if err != nil || typ != "image/png" || !bytes.Equal(data, imageBytes.Bytes()) {
		t.Fatalf("read type=%q len=%d err=%v", typ, len(data), err)
	}
	again, err := svc.ConfirmDraftAsset(t.Context(), scope, receipt)
	if err != nil || again.ID != asset.ID {
		t.Fatalf("repeated confirmation %+v: %v", again, err)
	}
}

func TestPushStoresCoverSeparatelyAndReusesLegacyMedia(t *testing.T) {
	s, scope := platformDraftFixture(t)
	db := s.Jobs.db
	s.Jobs.ids = testdb.IDGen(t, db, "official_platform_draft", "official_draft_asset", "official_draft_media")
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_draft_media WHERE appid=?", scope.AppID)
		testdb.Exec(t, db, "DELETE FROM official_draft_asset WHERE tenant_id=? AND appid=?", scope.TenantID, scope.AppID)
	})

	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	var coverUploads, bodyUploads int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/object":
			_, _ = w.Write(data.Bytes())
		case r.URL.Path == "/cgi-bin/material/add_material":
			coverUploads++
			_, _ = fmt.Fprintf(w, `{"media_id":"cover-%d"}`, coverUploads)
		case r.URL.Path == "/cgi-bin/media/uploadimg":
			bodyUploads++
			_, _ = w.Write([]byte(`{"url":"https://mmbiz.qpic.cn/body"}`))
		case r.URL.Path == "/cgi-bin/draft/add":
			// Confirmed image uploads must survive a rejected draft submission.
			_, _ = w.Write([]byte(`{"errcode":45009,"errmsg":"quota"}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client, err := storageClient(t, server.URL, int64(data.Len()))
	if err != nil {
		t.Fatal(err)
	}
	s.Storage = client
	s.Wx, s.Cache = wxopen.NewClient(wxopen.WithBaseURL(server.URL)), cache.NewLocal()
	s.Profiles, s.Tokens = publishTestAccount{}, publishTestAccount{}
	scope.Recheck = func(context.Context) error { return nil }
	ctx := t.Context()
	assetID := func(fileID int64) string {
		t.Helper()
		asset := DraftAsset{FileID: fileID, ContentType: "image/png", Size: int64(data.Len())}
		if err := s.Jobs.insertDraftAsset(ctx, scope, &asset); err != nil {
			t.Fatal(err)
		}
		return strconv.FormatInt(asset.ID, 10)
	}
	coverA, coverB, bodyAsset := assetID(9501), assetID(9502), assetID(9503)
	draft, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{
		Title: "图片上传", Content: `<p>正文</p><img data-draft-asset="` + bodyAsset + `">`, CoverAssetID: coverA,
	}})
	if err != nil {
		t.Fatal(err)
	}
	articleID := draft.Articles[0].ID
	var nextID int64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0)+1 FROM official_draft_media").Scan(&nextID); err != nil {
		t.Fatal(err)
	}
	testdb.Exec(t, db, "INSERT INTO official_draft_media(id,appid,file_id,article_id,media_value) VALUES(?,?,?,?,?)",
		nextID, scope.AppID, 9501, articleID, "cover-from-existing-version")
	// Start the same local counter after the fixture's seeded legacy row.
	s.Jobs.ids = testdb.IDGen(t, db, "official_platform_draft", "official_draft_asset", "official_draft_media", "official_draft_push")

	push := func() {
		t.Helper()
		result, err := s.PushPlatformDraft(ctx, scope, draft.ID, draft.Revision)
		if err != nil || result.WechatState != "failed" || result.Revision != draft.Revision {
			t.Fatalf("push = %+v, %v", result, err)
		}
	}
	push()
	if coverUploads != 0 || bodyUploads != 1 {
		t.Fatalf("legacy reuse: cover=%d body=%d", coverUploads, bodyUploads)
	}
	cover, _ := json.Marshal(coverB)
	draft, err = s.UpdatePlatformArticle(ctx, scope, draft.ID, draft.Articles[0].ID, draft.Articles[0].ArticleRevision, PlatformArticleInput{"cover_asset_id": cover})
	if err != nil {
		t.Fatal(err)
	}
	push()
	push()
	if coverUploads != 1 || bodyUploads != 1 {
		t.Fatalf("retry: cover=%d body=%d", coverUploads, bodyUploads)
	}
	var legacyRows int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM official_draft_media WHERE appid=? AND article_id=?", scope.AppID, articleID).Scan(&legacyRows); err != nil {
		t.Fatal(err)
	}
	if legacyRows != 1 {
		t.Fatalf("正文映射表出现了新的封面记录，封面行数 = %d", legacyRows)
	}
}

func storageClient(t *testing.T, host string, size int64) (*filestorage.Client, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Use, Ticket, Key string
			FileID           string `json:"file_id"`
		}
		if r.URL.Path != "/api/v1/internal/oa/storage" || json.NewDecoder(r.Body).Decode(&in) != nil {
			w.WriteHeader(400)
			return
		}
		var out any
		switch in.Use {
		case "wechat", "preview", "fetch":
			if in.FileID == "" {
				t.Error("missing file reference")
			}
			out = map[string]string{"url": host + "/object"}
		case "confirm":
			if in.Ticket != "receipt" || in.Key != "original" {
				t.Error("invalid receipt")
			}
			out = filestorage.File{ID: "9007199254740993", ContentType: "image/png", Size: size}
		default:
			t.Errorf("unexpected use %q", in.Use)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": out})
	}))
	t.Cleanup(srv.Close)
	p, err := provider.New(srv.URL, "ak_test", "test-only")
	if err != nil {
		return nil, err
	}
	return filestorage.New(p), nil
}
