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
	"time"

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

func TestRejectUnalignedSchedule(t *testing.T) {
	ctx := provider.WithAccess(t.Context(), provider.Access{Permissions: []string{"oa.publish"}})
	slot := time.Now().Add(time.Hour).Truncate(5 * time.Minute)
	for _, when := range []time.Time{slot.Add(time.Minute), slot.Add(time.Second), slot.Add(time.Nanosecond), slot.AddDate(0, 2, 0)} {
		_, err := (&Service{}).StartPublication(ctx, Scope{}, PublishInput{MediaID: "draft", Revision: "one", ScheduledAt: &when})
		var invalid InputError
		if !errors.As(err, &invalid) {
			t.Errorf("expected input error for %v, got %v", when, err)
		}
	}
}

func TestValidSchedule(t *testing.T) {
	for _, c := range []struct {
		now, when string
		want      bool
	}{
		{"2027-01-31T10:02:00", "2027-01-31T10:05:00", true},
		{"2027-01-31T10:05:00", "2027-01-31T10:05:00", false},
		{"2027-01-31T10:05:01", "2027-01-31T10:05:00", false},
		{"2027-01-31T10:05:00", "2027-02-28T10:05:00", true},
		{"2027-01-31T10:03:00", "2027-02-28T10:05:00", false},
		{"2028-01-31T10:03:00", "2028-02-29T10:00:00", true},
		{"2028-01-31T10:03:00", "2028-02-29T10:05:00", false},
		{"2026-12-31T23:59:00", "2027-01-01T00:00:00", true},
		{"2026-12-31T23:59:00", "2027-01-31T23:55:00", true},
		{"2026-12-31T23:59:00", "2027-02-01T00:00:00", false},
		{"2027-02-01T01:00:00", "2027-03-01T01:05:00", false},
	} {
		now, err := time.Parse(time.RFC3339, c.now+"+08:00")
		if err != nil {
			t.Fatal(err)
		}
		when, err := time.Parse(time.RFC3339, c.when+"+08:00")
		if err != nil {
			t.Fatal(err)
		}
		if validSchedule(now.UTC(), when.UTC()) != c.want {
			t.Errorf("%s -> %s: want %t", c.now, c.when, c.want)
		}
	}
}
