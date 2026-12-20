package officialcontent

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestImageProviderRecoversDuplicateReservation(t *testing.T) {
	const secret = "fixture-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		sig, parseErr := accesskey.Parse(r.Header, time.Now())
		if err != nil || parseErr != nil || !sig.Verify(r, body, secret) {
			t.Error("invalid signature")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/internal/oa/images/begin":
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"Result":{"id":"9007199254740995","held":"30","state":"running","stages":[{"image_spec":{"width":800,"height":600}}]},"Error":"started"}}`)
		case "/api/v1/internal/oa/images/submit":
			w.WriteHeader(504)
		case "/api/v1/internal/oa/images/model":
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"Result":{"ID":70,"Digest":"AQI=","Fragments":{"image_cover":"configured"}}}}`)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := provider.New(server.URL, "ak_images", secret)
	if err != nil {
		t.Fatal(err)
	}
	jobs := NewImageJobs(nil, client)
	model, err := jobs.Model(t.Context())
	if err != nil || model.ID != 70 || len(model.Digest) != 2 || model.Fragments["image_cover"] != "configured" {
		t.Fatalf("model = %+v, %v", model, err)
	}
	entry, err := jobs.Credits.BeginImage(t.Context(), aicredit.ImageBegin{})
	if !errors.Is(err, aicredit.ErrAlreadyStarted) || entry.ID != 9007199254740995 || entry.Held != 30 || len(entry.Stages) != 1 || entry.Stages[0].ImageSpec.Width != 800 {
		t.Fatalf("reservation = %+v, %v", entry, err)
	}
	if _, err := jobs.SubmitToAPIs(t.Context(), imageRun{}); !errors.Is(err, oaedit.ErrToAPIsSubmissionUnknown) {
		t.Fatalf("ambiguous submission = %v", err)
	}
}
