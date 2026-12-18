package main

import (
	"context"
	"strings"
	"testing"
)

func TestOpenAPIRequiresAuthorizationOrigin(t *testing.T) {
	t.Setenv("PROVIDER_URL", "https://provider.example")
	t.Setenv("PROVIDER_ACCESS_KEY", "ak_test_fixture")
	t.Setenv("PROVIDER_ACCESS_SECRET", strings.Repeat("a", 48))
	t.Setenv("OA_ENCRYPTION_KEY", strings.Repeat("b", 64))
	t.Setenv("OA_AUTH_ORIGIN", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx); err == nil || !strings.Contains(err.Error(), "OA_AUTH_ORIGIN") {
		t.Fatalf("open APIs must not register with incomplete configuration: %v", err)
	}
}
