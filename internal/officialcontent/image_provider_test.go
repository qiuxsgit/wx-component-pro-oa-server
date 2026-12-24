package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/gfs"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestImageProvider(t *testing.T) {
	const secret = "fixture-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		sig, parseErr := accesskey.Parse(r.Header, time.Now())
		if err != nil || parseErr != nil || r.Method != "POST" || !sig.Verify(r, body, secret) {
			t.Error("invalid signature")
			w.WriteHeader(401)
			return
		}
		var in map[string]string
		if json.Unmarshal(body, &in) != nil || in["workspace_id"] != "42" || in["actor_id"] != "9007199254740995" {
			t.Errorf("invalid scope %s", body)
		}
		if in["app_id"] != "wx_a" {
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"Error":"not_found"}}`)
			return
		}
		switch r.URL.Path {
		case "/api/v1/internal/oa/images/quote":
			if in["purpose"] != "cover" || in["prompt"] != "日出" || len(in) != 5 {
				t.Errorf("quote %s", body)
			}
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"Result":{"points":"30","quote_id":"quote"}}}`)
		case "/api/v1/internal/oa/images/jobs":
			if in["quote_id"] != "quote" || in["points"] != "30" || in["request_id"] != "req" || len(in) != 8 {
				t.Errorf("create %s", body)
			}
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"Result":{"id":"99","state":"running"}}}`)
		case "/api/v1/internal/oa/images/jobs/query":
			if (in["request_id"] != "req" && in["job_id"] != "99") || len(in) != 4 {
				t.Errorf("query %s", body)
			}
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"Result":{"id":"99","state":"succeeded","file":{"origin":"source","id":"17","content_type":"image/png","size":80}}}}`)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := provider.New(server.URL, "ak_images", secret)
	if err != nil {
		t.Fatal(err)
	}
	p := NewImageJobs(nil, client).provider
	scope := Scope{TenantID: 42, AppID: "wx_a"}
	const actor = 9007199254740995
	in := ImageJobInput{Prompt: "日出", Purpose: "cover"}
	q, err := p.quote(t.Context(), scope, actor, in)
	if err != nil || q.Points != 30 || q.QuoteID != "quote" {
		t.Fatalf("quote %+v: %v", q, err)
	}
	in.Points, in.QuoteID, in.RequestID = &q.Points, q.QuoteID, "req"
	job, err := p.create(t.Context(), scope, actor, in)
	if err != nil || job.ID != 99 || job.State != "running" {
		t.Fatalf("job %+v: %v", job, err)
	}
	for _, id := range []int64{0, 99} {
		result, err := p.query(t.Context(), scope, actor, id, "req")
		if err != nil || result.File.ID != "17" || result.File.ContentType != "image/png" {
			t.Fatalf("result %+v: %v", result, err)
		}
	}
	scope.AppID = "wx_b"
	if _, err := p.query(t.Context(), scope, actor, 99, "req"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross account %v", err)
	}
}

func TestImageConfigurationErrors(t *testing.T) {
	for code, want := range map[string]error{"prompt": oaedit.ErrPromptMissing, "storage": gfs.ErrNotConfigured, "quote_changed": aicredit.ErrQuoteChanged} {
		p := imageProvider{call: func(_ context.Context, _ string, _, out any) error {
			return json.Unmarshal([]byte(fmt.Sprintf(`{"Error":%q}`, code)), out)
		}}
		if _, err := p.quote(t.Context(), Scope{}, 1, ImageJobInput{}); !errors.Is(err, want) {
			t.Errorf("%s got %v", code, err)
		}
	}
}
