package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
)

func TestSessionUsesSignedBody(t *testing.T) {
	const secret = "test-only key material"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const body = `{"tenant_id":"42","appid":"wx1","session":"test-session"}`
		got, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			t.Errorf("request body: %v", readErr)
		}
		sig, err := accesskey.Parse(r.Header, time.Now())
		if string(got) != body || r.URL.Path != "/api/v1/internal/oa/session" || r.Header.Get("Cookie") != "" || err != nil || !sig.Verify(r, got, secret) {
			t.Error("session was not passed in a signed request body")
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := fmt.Fprint(w, `{"code":200,"data":{"operator_id":"91","can_manage_keys":true,"accounts":[{"appid":"wx1","name":"示例","type":"服务号"}]}}`); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer server.Close()
	c, err := New(server.URL, "ak_test", secret)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Session(context.Background(), "42", "wx1", "test-session")
	if err != nil || got.OperatorID != "91" || !got.CanManageKeys || len(got.Accounts) != 1 || got.Accounts[0].AppID != "wx1" {
		t.Fatalf("session: %+v, %v", got, err)
	}
}
