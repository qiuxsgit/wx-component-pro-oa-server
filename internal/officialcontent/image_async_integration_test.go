//go:build integration

package officialcontent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/filestorage"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestConcurrentImageQueriesReuseAsset(t *testing.T) {
	j, s, in := setupImageJob(t)
	store, err := storageClient(t, "https://files.example", 45)
	if err != nil {
		t.Fatal(err)
	}
	j.Content.Storage = store
	j.provider.call = func(_ context.Context, path string, input, output any) error {
		if path == "images/jobs" {
			return json.Unmarshal([]byte(`{"Result":{"id":"54","state":"running"}}`), output)
		}
		req := input.(imageRequest)
		if path != "images/jobs/query" || req.JobID != 54 || req.ActorID != 9 {
			t.Errorf("unexpected %s, %+v", path, req)
		}
		return json.Unmarshal([]byte(`{"Result":{"id":"54","state":"succeeded","charged_points":"30","file":{"id":"37","content_type":"image/png","size":45}}}`), output)
	}
	ctx := t.Context()
	job, err := j.Start(ctx, s, 9, in)
	if err != nil {
		t.Fatal(err)
	}
	ids := make(chan int64, 2)
	for range 2 {
		go func() {
			result, err := j.Get(ctx, s, job.ID)
			if err != nil || result.ChargedPoints != 30 {
				t.Errorf("result %+v, %v", result, err)
			}
			ids <- result.AssetID
		}()
	}
	id := <-ids
	if second := <-ids; id == 0 || id != second {
		t.Fatalf("assets %d, %d", id, second)
	}
	items, err := j.List(ctx, s, in.DraftID, in.ArticleID)
	if err != nil || len(items) != 1 || items[0].AssetID != id {
		t.Fatalf("history %+v, %v", items, err)
	}
	var count int
	if err := j.Content.Jobs.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM official_draft_asset WHERE tenant_id=? AND appid=? AND file_id=37", s.TenantID, s.AppID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("asset count %d, %v", count, err)
	}
}

func TestGeneratedAssetFirstBindingChecksStorageWithoutReplayingJob(t *testing.T) {
	j, s, in := setupImageJob(t)
	in.Purpose = "cover"
	var available atomic.Bool
	var previews atomic.Int32
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["use"] != "fetch" || body["file_id"] != "37" {
			t.Errorf("unexpected storage request %+v", body)
		}
		previews.Add(1)
		if available.Load() {
			_, _ = io.WriteString(w, `{"code":200,"data":{"url":"https://files.example/37"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":200,"data":{"error":"origin"}}`)
	}))
	defer storage.Close()
	remote, err := provider.New(storage.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	j.Content.Storage = filestorage.New(remote)
	submits := 0
	pending := true
	j.provider.call = func(_ context.Context, path string, _, out any) error {
		if path == "images/jobs" {
			submits++
			return json.Unmarshal([]byte(`{"Result":{"id":"54","state":"running"}}`), out)
		}
		return json.Unmarshal([]byte(fmt.Sprintf(`{"Result":{"id":"54","state":"succeeded","charged_points":"30","billing_pending":%t,"file":{"id":"37","content_type":"image/png","size":45}}}`, pending)), out)
	}
	ctx := t.Context()
	job, err := j.Start(ctx, s, 9, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Get(ctx, s, job.ID); err == nil || !strings.Contains(err.Error(), "存储来源") {
		t.Fatalf("bound stale result: %v", err)
	}
	unlinked, err := j.Content.Jobs.imageJob(ctx, s, job.ID)
	if err != nil || unlinked.AssetID != 0 || unlinked.State != "" {
		t.Fatalf("stale result persisted: %+v %v", unlinked, err)
	}
	available.Store(true)
	linked, err := j.Get(ctx, s, job.ID)
	if err != nil || linked.AssetID == 0 || linked.FetchURL != "https://files.example/37" || !linked.BillingPending {
		t.Fatalf("failed to recover: %+v %v", linked, err)
	}
	available.Store(false)
	pending = false
	final, err := j.Get(ctx, s, job.ID)
	if err != nil || final.AssetID != linked.AssetID || final.BillingPending || previews.Load() != 2 || submits != 1 {
		t.Fatalf("billing refresh: %+v %v previews=%d submits=%d", final, err, previews.Load(), submits)
	}
}
