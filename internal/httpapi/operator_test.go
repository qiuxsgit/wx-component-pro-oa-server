package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestOperatorCookieRenewal(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"active", nil, 200},
		{"expired", provider.ErrSession, 401},
		{"forbidden", provider.ErrForbidden, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := New(func(context.Context) error { return nil })
			operatorRoutes(engine.Group("/api/oa/v1", noStore), testSessions{tc.err})
			request := httptest.NewRequest(http.MethodGet, "/api/oa/v1/tenants/42/authorizers/wx1/context", nil)
			request.AddCookie(&http.Cookie{Name: sessionCookie, Value: "test-only-session"})
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, request)
			if w.Code != tc.want || strings.Contains(w.Body.String(), "session_max_age") || strings.Contains(w.Body.String(), "test-only-session") {
				t.Fatalf("invalid operator response: %d %s", w.Code, w.Body.String())
			}
			cookies := w.Result().Cookies()
			if tc.want == 200 {
				for _, field := range []string{`"nickname":"小周"`, `"phone_masked":"138****0000"`, `"workspace_name":"测试空间"`, `"head_img":"/avatar"`} {
					if !strings.Contains(w.Body.String(), field) {
						t.Errorf("missing %s", field)
					}
				}
				if len(cookies) != 1 || cookies[0].Name != sessionCookie || cookies[0].Value != "test-only-session" ||
					cookies[0].MaxAge != 3600 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].Path != "/" || cookies[0].Domain != "" {
					t.Fatalf("wrong cookie attributes: %v", cookies)
				}
			} else if len(cookies) != 0 {
				t.Fatal("denied sessions must not renew cookies")
			}
		})
	}
}

type testSessions struct{ err error }

func (s testSessions) Session(context.Context, string, string, string) (provider.Operator, error) {
	var op provider.Operator
	if err := json.Unmarshal([]byte(`{"operator_id":"7","session_max_age":3600,"nickname":"小周","phone_masked":"138****0000","workspace_name":"测试空间","accounts":[{"appid":"wx1","head_img":"/avatar"}]}`), &op); err != nil {
		return op, err
	}
	return op, s.err
}
