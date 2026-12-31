package wxopen

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMiniLinksWire(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Query().Get("access_token") != "oa-token" {
			t.Error("wrong request")
		}
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/cgi-bin/wxopen/wxamplinkget":
			if len(body) > 0 {
				t.Errorf("unexpected body %s", body)
			}
			_, _ = w.Write([]byte(`{"errcode":0,"wxopens":{"items":[{"appid":"wx1","nickname":"demo","email":"secret","status":1,"selected":0},{"status":3}]}}`))
			return
		case "/cgi-bin/wxopen/wxamplink":
			if string(body) != `{"appid":"wx1","notify_users":0,"show_profile":1}` {
				t.Error(string(body))
			}
		case "/cgi-bin/wxopen/wxampunlink":
			if string(body) != `{"appid":"wx1"}` {
				t.Error(string(body))
			}
		default:
			t.Error(r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	defer srv.Close()
	c := NewClient(WithBaseURL(srv.URL))
	ctx := t.Context()
	items, err := c.MiniLinks(ctx, "oa-token")
	b, _ := json.Marshal(items)
	if err != nil || len(items) != 2 || items[0].AppID != "wx1" || items[1].Status != 3 || strings.Contains(string(b), "secret") || !strings.Contains(string(b), `"selected":0`) {
		t.Fatal(err, string(b))
	}
	if err = c.LinkMiniProgram(ctx, "oa-token", "wx1", false, true); err != nil {
		t.Fatal(err)
	}
	if err = c.UnlinkMiniProgram(ctx, "oa-token", "wx1"); err != nil {
		t.Fatal(err)
	}
}
