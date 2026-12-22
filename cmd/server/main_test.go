package main

import (
	"context"
	"strings"
	"testing"
)

func TestOpenAPIRequiresProvider(t *testing.T) {
	t.Setenv("REDIS_DB", "")
	t.Setenv("PROVIDER_URL", "")
	t.Setenv("PROVIDER_ACCESS_KEY", "ak_test_fixture")
	t.Setenv("PROVIDER_ACCESS_SECRET", strings.Repeat("a", 48))
	t.Setenv("OA_ENCRYPTION_KEY", strings.Repeat("b", 64))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx); err == nil || !strings.Contains(err.Error(), "PROVIDER_URL") {
		t.Fatalf("open APIs must not register with incomplete configuration: %v", err)
	}
}

func TestInvalidRedisDBStopsStartup(t *testing.T) {
	t.Setenv("REDIS_DB", "-1")
	t.Setenv("PROVIDER_URL", "")
	t.Setenv("PROVIDER_ACCESS_KEY", "ak_test_fixture")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx); err == nil || !strings.Contains(err.Error(), "REDIS_DB") {
		t.Fatalf("expected REDIS_DB error, got %v", err)
	}
}
