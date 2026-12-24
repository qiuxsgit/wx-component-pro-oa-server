package officialcontent

import (
	"context"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestImageFileToDraftAsset(t *testing.T) {
	file := imageFile{Origin: "source", ID: "9007199254740993", ContentType: "image/png", Size: 42}
	if _, err := file.draftAsset("other"); err == nil {
		t.Error("accepted mismatched source")
	}
	asset, err := file.draftAsset("source")
	if err != nil || asset.GFSFileID != 9007199254740993 || asset.Size != 42 || asset.ContentType != "image/png" {
		t.Fatalf("asset %+v, %v", asset, err)
	}
	file.ID = "https://bucket/object"
	if _, err := file.draftAsset("source"); err == nil {
		t.Error("accepted URL as GFS identifier")
	}
}

func TestImageHistoryUsesSavedAsset(t *testing.T) {
	job := ImageJob{ID: 19, remoteID: 98, AssetID: 71, State: "succeeded", ChargedPoints: 25}
	got, err := (ImageJobs{}).refresh(t.Context(), Scope{TenantID: 42, AppID: "wx_a"}, job)
	if err != nil || got != job {
		t.Fatalf("history %+v %v", got, err)
	}
}

func TestImageJobRejectsDifferentRemoteID(t *testing.T) {
	_, err := (ImageJobs{}).apply(t.Context(), Scope{}, ImageJob{remoteID: 18}, imageResult{ID: 19, State: "succeeded"})
	if err != ErrNotFound {
		t.Fatalf("different remote id accepted: %v", err)
	}
}

func TestImagePendingBillingRechecksWithoutHidingDeliveredAsset(t *testing.T) {
	job := ImageJob{ID: 19, remoteID: 98, AssetID: 71, State: "succeeded", BillingPending: true}
	calls := 0
	jobs := ImageJobs{provider: imageProvider{call: func(_ context.Context, path string, _, _ any) error {
		if path != "images/jobs/query" {
			t.Fatalf("unexpected action %s", path)
		}
		calls++
		if calls == 1 {
			return provider.ErrUnavailable
		}
		return ErrNotFound
	}}}
	got, err := jobs.refresh(t.Context(), Scope{}, job)
	if err != nil || got != job || calls != 1 {
		t.Fatalf("did not preserve delivered result %+v: %v", got, err)
	}
	if _, err := jobs.refresh(t.Context(), Scope{}, job); err != ErrNotFound {
		t.Fatalf("invisible result %v", err)
	}
}
