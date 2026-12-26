package migration

import (
	"os"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"github.com/redis/go-redis/v9"
)

func TestUnionIDSequence(t *testing.T) {
	db := testdb.Open(t)
	addr := os.Getenv("OA_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("OA_TEST_REDIS_ADDR not set")
	}
	ctx := t.Context()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close() //nolint:errcheck // Test connection.
	if err := EnsureSequences(ctx, db, rdb); err != nil {
		t.Fatal(err)
	}
	var high int64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM oa_union_identity").Scan(&high); err != nil {
		t.Fatal(err)
	}
	seq, err := rdb.Get(ctx, "wxcp:oa:idseq:oa_union_identity").Int64()
	if err != nil || seq < high {
		t.Fatal(seq, high, err)
	}
}
