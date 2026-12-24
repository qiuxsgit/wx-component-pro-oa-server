package filestorage

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestReadPurpose(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/object" {
			_, _ = fmt.Fprint(w, "image")
			return
		}
		var in map[string]string
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		calls++
		if in["tenant_id"] != "42" || in["appid"] != "wx-demo" || in["binding"] != "bound" || in["file_id"] != "9007199254740993" {
			t.Errorf("unexpected reference %+v", in)
		}
		switch in["use"] {
		case "fetch":
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"url":"https://oss.example/direct"}}`)
		case "preview":
			_, _ = fmt.Fprintf(w, `{"code":200,"data":{"URL":"https://bucket.example/preview/%d"}}`, calls)
		case "wechat":
			_, _ = fmt.Fprintf(w, `{"code":200,"data":{"URL":"http://%s/object"}}`, r.Host)
		default:
			t.Errorf("unexpected purpose %v", in)
		}
	}))
	defer srv.Close()
	remote, err := provider.New(srv.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	c := New(remote)
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: 42, AppID: "wx-demo", Binding: "bound"})
	const file = 9007199254740993
	data, err := c.ReadObject(ctx, file, 5)
	if err != nil || string(data) != "image" {
		t.Fatalf("internal read %q, %v", data, err)
	}
	for i := 2; i <= 3; i++ {
		url, err := c.PreviewURL(ctx, file)
		if err != nil || url != fmt.Sprintf("https://bucket.example/preview/%d", i) {
			t.Fatalf("preview %q, %v", url, err)
		}
	}
	url, err := c.FetchURL(ctx, file)
	if err != nil || url != "https://oss.example/direct" {
		t.Fatal("missing browser fetch URL", err)
	}
}

func TestDirectUploadScopeAndReceipt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Tenant                                 string `json:"tenant_id"`
			Actor                                  string `json:"actor_id"`
			AppID, Binding, Use, Name, Ticket, Key string
			Size                                   int64
		}
		if r.URL.Path != "/api/v1/internal/oa/storage" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Tenant != "42" || in.Actor != "9" || in.AppID != "wx-demo" || in.Binding != "bound" {
			t.Errorf("unexpected scope: %+v", in)
		}
		switch in.Use {
		case "prepare":
			if in.Name != "x.png" || in.Size != 12 || in.Key != "" {
				t.Errorf("unexpected request: %+v", in)
			}
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"url":"https://bucket.example/","provider":"oss","fields":{"key":"draft/1.png"},"ticket":"bound-file"}}`)
		case "confirm":
			if in.Ticket != "bound-file" || in.Key != "draft/1.png" {
				_, _ = fmt.Fprint(w, `{"code":200,"data":{"error":"invalid"}}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"id":"9223372036854775807","content_type":"image/png","size":12}}`)
		default:
			t.Errorf("unexpected use %s", in.Use)
		}
	}))
	defer srv.Close()
	remote, err := provider.New(srv.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	c := New(remote)
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: 42, AppID: "wx-demo", Binding: "bound", UserID: 9})
	form, err := c.Prepare(ctx, Request{Name: "x.png", Size: 12, ContentType: "image/png"})
	if err != nil || form.Provider != "oss" {
		t.Fatalf("form %+v %v", form, err)
	}
	file, err := c.Confirm(ctx, Receipt{Ticket: form.Ticket, Key: form.Fields["key"]})
	if err != nil || file.ID != "9223372036854775807" || file.Size != 12 || file.ContentType != "image/png" {
		t.Fatalf("file %+v %v", file, err)
	}
	if _, err = c.Confirm(ctx, Receipt{Ticket: form.Ticket, Key: "other"}); err != ErrInvalid {
		t.Fatalf("accepted wrong receipt %v", err)
	}
}
