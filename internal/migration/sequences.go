package migration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"

	"github.com/redis/go-redis/v9"
)

// Menu records and their nested drafts share the same sequence. Pending
// publication snapshots can retain IDs after the original draft was removed.
func menuDraftHigh(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int64, error) {
	var high int64
	err := db.QueryRowContext(ctx, `SELECT GREATEST(
   COALESCE((SELECT MAX(d.draft_id) FROM official_menu_workspace w,
    JSON_TABLE(w.drafts,'$[*]' COLUMNS(draft_id BIGINT PATH '$.id')) d),0),
   COALESCE((SELECT MAX(CAST(JSON_UNQUOTE(JSON_EXTRACT(operation,'$.draft.id')) AS SIGNED)) FROM official_menu_pending),0))`).Scan(&high)
	return high, err
}

// EnsureSequences raises OA's 1/1 idgen counters before accepting operations writes.
func EnsureSequences(ctx context.Context, db *sql.DB, rdb *redis.Client) error {
	for _, name := range []string{"oa_union_identity", "official_fan", "official_fan_tag", "official_fan_log", "official_mass_settings", "official_mass_batch", "official_analytics_day", "official_image_link", "official_topic", "official_content_plan"} {
		var high int64
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM "+name).Scan(&high); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if _, err := raise(ctx, rdb, "wxcp:oa:idseq:"+name, high, true); err != nil {
			return err
		}
	}
	return Sequences(ctx, db, rdb, nil, nil, true, io.Discard)
}

// Sequences optionally accounts for deleted IDs in the old provider's 1/1 counters.
func Sequences(ctx context.Context, db *sql.DB, rdb, source *redis.Client, planned map[string]int64, execute bool, out io.Writer) error {
	for _, table := range tables {
		var high int64
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM "+table).Scan(&high); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		high = max(0, high, planned[table])
		if table == "official_menu_workspace" {
			drafts, err := menuDraftHigh(ctx, db)
			if err != nil {
				return err
			}
			high = max(high, drafts)
		}
		if source != nil {
			old, err := source.Get(ctx, "wxcp:idseq:"+table).Int64()
			if err != nil && !errors.Is(err, redis.Nil) {
				return err
			}
			high = max(high, old)
		}
		key := "wxcp:oa:idseq:" + table
		current, err := raise(ctx, rdb, key, high, execute)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if _, err := fmt.Fprintf(out, "%s current=%d required=%d\n", key, current, high); err != nil {
			return err
		}
	}
	return nil
}

// WATCH keeps concurrent starts from lowering a counter and avoids Lua float rounding of BIGINT.
func raise(ctx context.Context, rdb *redis.Client, key string, high int64, execute bool) (int64, error) {
	var current int64
	for {
		err := rdb.Watch(ctx, func(tx *redis.Tx) error {
			n, err := tx.Get(ctx, key).Int64()
			if err != nil && !errors.Is(err, redis.Nil) {
				return err
			}
			current = n
			if !execute || err == nil && n >= high {
				return nil
			}
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				pipe.Set(ctx, key, high, 0)
				return nil
			})
			return err
		}, key)
		if !errors.Is(err, redis.TxFailedErr) {
			return current, err
		}
	}
}
