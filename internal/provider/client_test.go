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

func TestOfflineAccess(t *testing.T) {
	const secret = "test-only credential"
	count := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sig, err := accesskey.Parse(r.Header, time.Now())
		if r.Header.Get("Cookie") != "" || err != nil || !sig.Verify(r, body, secret) {
			t.Error("invalid signature")
		}
		switch r.URL.Path {
		case "/api/v1/internal/oa/task-access":
			if string(body) != `{"tenant_id":"42","appid":"wx1","binding":"bind","user_id":"9"}` {
				t.Error(string(body))
			}
			count++
			keys := `["oa.mass.send"]`
			if count > 1 {
				keys = "[]"
			}
			_, _ = fmt.Fprintf(w, `{"code":200,"data":{"operator_id":"9","binding":"bind","actor":"周","func_ids":[7],"verified":true,"service_account":true,"permissions":%s}}`, keys)
		case "/api/v1/internal/oa/account":
			if string(body) != `{"tenant_id":"42","appid":"wx1","capability":"operations","binding":"bind"}` {
				t.Error(string(body))
			}
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"cmp","binding":"bind","func_ids":[7],"verified":true,"service_account":true}}`)
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "ak_test", secret)
	if err != nil {
		t.Fatal(err)
	}
	a, err := client.TaskAccess(t.Context(), 42, 9, "wx1", "bind")
	if err != nil || !a.Verified || !a.ServiceAccount || a.Actor != "周" || a.UserID != 9 || len(a.Permissions) != 1 || a.Session != "" || len(a.FuncIDs) != 1 {
		t.Fatalf("%+v %v", a, err)
	}
	if err := a.Check(t.Context(), "oa.mass.send"); err != ErrForbidden {
		t.Fatal("permission revoked", err)
	}
	b, err := client.AccountAccess(t.Context(), 42, "wx1", "bind")
	if err != nil || !b.Verified || !b.ServiceAccount || b.UserID != 0 || len(b.Permissions) != 0 || b.Session != "" || len(b.FuncIDs) != 1 || b.Check(t.Context(), "") == nil {
		t.Fatalf("%+v %v", b, err)
	}
}

func TestWorkspaceSession(t *testing.T) {
	const secret = "test-only credential"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sig, err := accesskey.Parse(r.Header, time.Now())
		if err != nil || !sig.Verify(r, body, secret) || r.URL.Path != "/api/v1/internal/oa/workspace-session" {
			t.Error("wrong signed endpoint")
		}
		switch string(body) {
		case `{"tenant_id":"42","session":"ref","creator_id":"9"}`:
			_, _ = io.WriteString(w, `{"code":200,"data":{"operator_id":"91","can_take_over":true,"role":"owner","accounts":[{"appid":"wx1","binding":"current"}]}}`)
		case `{"tenant_id":"42","session":"expired"}`:
			_, _ = io.WriteString(w, `{"code":401,"subCode":40101}`)
		default:
			t.Error("unexpected payload")
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "ak_test", secret)
	if err != nil {
		t.Fatal(err)
	}
	op, err := client.WorkspaceSession(t.Context(), "42", "ref", "9")
	if err != nil || !op.CanTakeOver || op.OperatorID != "91" || len(op.Accounts) != 1 || op.Accounts[0].Binding != "current" {
		t.Fatal(op, err)
	}
	if _, err := client.WorkspaceSession(t.Context(), "42", "expired", ""); err != ErrSession {
		t.Fatal(err)
	}
}
