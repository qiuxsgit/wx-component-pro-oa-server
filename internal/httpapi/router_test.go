package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHealth(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"ready", nil, http.StatusOK},
		{"dependency unavailable", errors.New("private DSN"), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			New(func(context.Context) error { return tc.err }).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
			if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private DSN") {
				t.Fatalf("unexpected health response: %d, %v, %s", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}

func TestJSONBodyCharset(t *testing.T) {
	for _, tc := range []struct {
		contentType string
		accepted    bool
	}{
		{"application/json", true},
		{"application/json; charset=utf-8", true},
		{"application/json; charset=UTF-8", true},
		{"application/json; charset=\"Utf-8\"", true},
		{"application/json; charset=gbk", false},
		{"text/plain; charset=UTF-8", false},
	} {
		t.Run(tc.contentType, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			const raw = `{ "msg": "测试" }`
			c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", tc.contentType)
			got, err := jsonBody(c)
			if (err == nil) != tc.accepted || tc.accepted && string(got) != raw {
				t.Fatalf("jsonBody: accepted=%t, expected %t", err == nil, tc.accepted)
			}
		})
	}
}
