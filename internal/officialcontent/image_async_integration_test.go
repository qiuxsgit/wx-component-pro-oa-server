//go:build integration

package officialcontent

import (
	"context"
	"encoding/json"
	"testing"
)

func TestConcurrentImageQueriesReuseAsset(t *testing.T) {
	j, s, in := setupImageJob(t)
	j.provider.call = func(_ context.Context, path string, input, output any) error {
		if path == "images/jobs" {
			return json.Unmarshal([]byte(`{"Result":{"id":"54","state":"running"}}`), output)
		}
		req := input.(imageRequest)
		if path != "images/jobs/query" || req.JobID != 54 || req.ActorID != 9 {
			t.Errorf("unexpected %s, %+v", path, req)
		}
		return json.Unmarshal([]byte(`{"Result":{"id":"54","state":"succeeded","charged_points":"30","file":{"origin":"source","id":"37","content_type":"image/png","size":45}}}`), output)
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
	if err := j.Content.Jobs.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM official_draft_asset WHERE tenant_id=? AND appid=? AND gfs_file_id=37", s.TenantID, s.AppID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("asset count %d, %v", count, err)
	}
}
