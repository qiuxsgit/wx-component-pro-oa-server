package officialcontent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestMCPGrantIsPrivateAndCheckedBeforeScheduledDelivery(t *testing.T) {
	grant := provider.MCPGrant{TenantID: 10, AppID: "wx", UserID: 9, Binding: "binding", TokenID: 987, Version: 3, Tool: "mass_send"}
	original := PublishJob{private: taskData{MCP: &grant}}
	raw, err := marshalTask(&original)
	if err != nil {
		t.Fatal(err)
	}
	var restored taskRecord
	if err := json.Unmarshal(raw, &restored); err != nil || restored.Task.MCP == nil || *restored.Task.MCP != grant {
		t.Fatal(restored, err)
	}
	public, _ := json.Marshal(original)
	if strings.Contains(string(public), "token_id") || strings.Contains(string(public), "binding") {
		t.Fatal(string(public))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got provider.MCPGrant
		if r.URL.Path != "/api/v1/internal/oa/mcp-access" || json.NewDecoder(r.Body).Decode(&got) != nil || got != grant {
			t.Error(r.URL.Path, got)
		}
		_, _ = fmt.Fprint(w, `{"code":403}`)
	}))
	defer server.Close()
	c, err := provider.New(server.URL, "ak_test", "local-test-key-value-is-not-real")
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Task.MCP.Check(context.Background(), c); !errors.Is(err, provider.ErrForbidden) {
		t.Fatal(err)
	}
}
