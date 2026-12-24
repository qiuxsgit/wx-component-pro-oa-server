package gfs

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
		if in["FileID"] == "" {
			_, _ = fmt.Fprint(w, `{"code":200,"data":{"Origin":"source"}}`)
			return
		}
		calls++
		if in["tenant_id"] != "42" || in["appid"] != "wx-demo" || in["binding"] != "bound" || in["Origin"] != "source" || in["FileID"] != "9007199254740993" {
			t.Errorf("unexpected reference %+v", in)
		}
		switch in["Use"] {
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
	c, err := FromProvider(t.Context(), remote)
	if err != nil {
		t.Fatal(err)
	}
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
}
