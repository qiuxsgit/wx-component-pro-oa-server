//go:build integration

package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/gfs"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
)

func setupImageJob(t *testing.T) (ImageJobs, Scope, ImageJobInput) {
	t.Helper()
	svc, s := platformDraftFixture(t)
	db := svc.Jobs.db
	svc.Jobs.ids = testdb.IDGen(t, db, "official_platform_draft", "official_draft_asset", "official_image_link")
	t.Cleanup(func() {
		for _, table := range []string{"official_image_link", "official_draft_asset"} {
			testdb.Exec(t, db, "DELETE FROM "+table+" WHERE tenant_id=? AND appid=?", s.TenantID, s.AppID)
		}
	})
	s.Recheck = func(context.Context) error { return nil }
	store, err := storageClient(t, "", "source")
	if err != nil {
		t.Fatal(err)
	}
	svc.GFS = func(context.Context) (*gfs.Client, error) { return store, nil }
	draft, err := svc.CreatePlatformDraft(t.Context(), s, []PlatformArticle{{Title: "文章"}})
	if err != nil {
		t.Fatal(err)
	}
	points := int64(30)
	return ImageJobs{Content: svc}, s, ImageJobInput{DraftID: draft.ID, ArticleID: draft.Articles[0].ID, Purpose: "body", Prompt: "海边", Points: &points, QuoteID: "quote", RequestID: "c18ac098-774b-45c9-a5e5-6739c9d04d95"}
}

func TestLostImageResponseRecoveredWithSameRequest(t *testing.T) {
	j, s, in := setupImageJob(t)
	calls := 0
	j.provider.call = func(_ context.Context, path string, input, output any) error {
		calls++
		req := input.(imageRequest)
		if req.ActorID != 9 || req.RequestID != in.RequestID || req.JobID != 0 {
			t.Fatalf("bad request: %+v", req)
		}
		if calls == 1 && path == "images/jobs" {
			return provider.ErrUnavailable
		}
		if path != "images/jobs/query" {
			t.Fatalf("unexpected call %s", path)
		}
		return json.Unmarshal([]byte(`{"Result":{"id":"54","state":"running","frozen_points":"30"}}`), output)
	}
	job, err := j.Start(t.Context(), s, 9, in)
	if err != nil || job.ID <= 0 || job.FrozenPoints != 30 || calls != 2 {
		t.Fatalf("job=%+v err=%v calls=%d", job, err, calls)
	}
	other := s
	other.AppID = "wx_other"
	if _, err = j.Get(t.Context(), other, job.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross account %v", err)
	}
	other = s
	other.TenantID++
	if _, err = j.Get(t.Context(), other, job.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross workspace %v", err)
	}
	in.Prompt = "另一张"
	if _, err = j.Start(t.Context(), s, 9, in); !errors.Is(err, aicredit.ErrDuplicate) {
		t.Fatalf("changed input %v", err)
	}
}

func TestImageHistoryScopeAfterRebinding(t *testing.T) {
	j, s, in := setupImageJob(t)
	j.provider.call = func(_ context.Context, path string, _, out any) error {
		if path == "images/jobs" {
			return json.Unmarshal([]byte(`{"Result":{"id":"54","state":"running"}}`), out)
		}
		return json.Unmarshal([]byte(`{"Error":"not_found"}`), out)
	}
	before := provider.WithAccess(t.Context(), provider.Access{Binding: "first"})
	old, err := j.Start(before, s, 9, in)
	if err != nil {
		t.Fatal(err)
	}
	after := provider.WithAccess(t.Context(), provider.Access{Binding: "second"})
	for _, ctx := range []context.Context{before, after} {
		if _, err := j.Get(ctx, s, old.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("old detail %v", err)
		}
		items, err := j.List(ctx, s, in.DraftID, in.ArticleID)
		if err != nil || len(items) != 0 {
			t.Fatalf("old history %+v, %v", items, err)
		}
	}
	next, err := j.Start(after, s, 9, in)
	if err != nil || next.ID == old.ID {
		t.Fatalf("new binding reused old link %+v, %v", next, err)
	}
}
