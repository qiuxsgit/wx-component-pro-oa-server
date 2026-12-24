// Package migration copies the legacy operations tables while both services' writers are paused.
package migration

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

var tables = []string{
	"official_publish_job", "official_platform_draft", "official_draft_asset",
	"official_draft_push", "official_draft_push_link", "official_draft_media",
	"official_image_job", "official_image_job_request", "official_image_job_input",
	"official_image_job_attempt", "official_image_job_toapis", "official_image_job_webhook_event",
	"official_menu_workspace", "official_menu_pending", "official_reply",
}

// Match authorizer.OABinding in the same read-only snapshot. Keep stale rules unbound.
const replies = `SELECT r.*, a.tenant_bound_at AS ownership_binding
 FROM official_reply r LEFT JOIN authorizer a
 ON a.tenant_id=r.tenant_id
 AND CAST(a.appid AS BINARY)=CAST(r.authorizer_appid AS BINARY)
 AND a.account_type=1 AND a.auth_status=1 AND a.tenant_bound_at IS NOT NULL
 AND (a.unauthorized_at IS NULL OR a.tenant_bound_at>=a.unauthorized_at)
 AND EXISTS (SELECT 1 FROM tenant t WHERE t.id=a.tenant_id AND t.status=1)`

// Copy requires parseTime=false on both connections to retain the original DATETIME text.
// It returns the maximum positive IDs, including rows only planned in dry-run mode.
func Copy(ctx context.Context, source, target *sql.DB, loc *time.Location, execute bool, out io.Writer) (map[string]int64, error) {
	src, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer src.Rollback() //nolint:errcheck // read-only snapshot
	// The old wallet used the presence of the active OA attempt to preserve
	// the hold. Refuse cutover until the wallet owns that decision itself.
	var pending int
	if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM official_image_job_attempt a
 JOIN official_image_job j ON j.id=a.active_job_id
 LEFT JOIN oa_credit_entry e ON e.id=j.credit_id AND e.tenant_id=j.tenant_id AND BINARY e.appid=BINARY j.appid
 WHERE j.credit_id<>0 AND (e.id IS NULL OR (e.state='running' AND COALESCE(JSON_EXTRACT(e.stages,'$[0].async_image'),0)<>1))`).Scan(&pending); err != nil {
		return nil, err
	}
	if pending > 0 {
		return nil, fmt.Errorf("存在 %d 笔未核对的异步生图冻结，请在源库检查账本并执行 sqls/prepare-source.sql", pending)
	}
	dst, err := target.BeginTx(ctx, &sql.TxOptions{ReadOnly: !execute, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer dst.Rollback() //nolint:errcheck // rollback unless committed
	ids := make(map[string]int64)
	for _, table := range tables {
		id, err := copyTable(ctx, src, dst, table, loc, execute, out)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", table, err)
		}
		ids[table] = id
	}
	if execute {
		if err := dst.Commit(); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func copyTable(ctx context.Context, src, dst *sql.Tx, table string, loc *time.Location, execute bool, out io.Writer) (int64, error) {
	query := "SELECT * FROM " + table
	if table == "official_reply" {
		query = replies
	}
	rows, err := src.QueryContext(ctx, query)
	if err != nil {
		return 0, err
	}
	defer rows.Close() //nolint:errcheck // checked by rows.Err
	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	schema, err := dst.QueryContext(ctx, "SELECT * FROM "+table+" LIMIT 0")
	if err != nil {
		return 0, err
	}
	want, err := schema.Columns()
	if closeErr := schema.Close(); closeErr != nil {
		return 0, closeErr
	}
	// New file references are populated by admin-cli after importing the original columns.
	if !slices.Equal(cols, want) {
		switch table {
		case "official_draft_push":
			want = slices.DeleteFunc(want, func(c string) bool { return c == "platform_articles" })
		case "official_platform_draft":
			want = slices.DeleteFunc(want, func(c string) bool { return c == "storage_cover_uploads" })
		case "official_draft_asset", "official_draft_media":
			want = slices.DeleteFunc(want, func(c string) bool { return c == "file_id" })
		}
	}
	if err != nil || !slices.Equal(cols, want) || cols[0] != "id" {
		return 0, fmt.Errorf("列不一致，源 %v，目标 %v", cols, want)
	}
	var existing int
	if err := dst.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&existing); err != nil {
		return 0, err
	}
	columns := "`" + strings.Join(want, "`,`") + "`"
	lookup := "SELECT " + columns + " FROM " + table + " WHERE id=?"
	insert := "INSERT INTO " + table + " (" + columns + ") VALUES (?" + strings.Repeat(",?", len(cols)-1) + ")"
	var high int64
	var added, matched, unbound int
	row, saved := make([]sql.NullString, len(cols)), make([]sql.NullString, len(cols))
	from, to, args := make([]any, len(cols)), make([]any, len(cols)), make([]any, len(cols))
	for i := range cols {
		from[i], to[i] = &row[i], &saved[i]
	}
	for rows.Next() {
		if err := rows.Scan(from...); err != nil {
			return 0, err
		}
		id, err := strconv.ParseInt(row[0].String, 10, 64)
		if err != nil {
			return 0, err
		}
		high = max(high, id)
		if table == "official_reply" {
			binding := &row[len(cols)-1]
			if binding.Valid {
				bound, err := time.ParseInLocation(time.DateTime, binding.String, loc)
				if err != nil {
					return 0, err
				}
				binding.String = strconv.FormatInt(bound.UnixMicro(), 10)
			} else {
				unbound++
			}
		}
		err = sql.ErrNoRows
		if existing > 0 {
			err = dst.QueryRowContext(ctx, lookup, id).Scan(to...)
		}
		switch err {
		case nil:
			matched++
		case sql.ErrNoRows:
			added++
			if !execute {
				continue
			}
			for i := range row {
				args[i] = row[i]
				if cols[i] == "api_key_sha256" {
					args[i] = []byte(row[i].String)
				}
			}
			if _, err := dst.ExecContext(ctx, insert, args...); err != nil {
				return 0, fmt.Errorf("写入 id=%d: %w", id, err)
			}
			if err := dst.QueryRowContext(ctx, lookup, id).Scan(to...); err != nil {
				return 0, err
			}
		default:
			return 0, err
		}
		for i := range row {
			if row[i] != saved[i] {
				return 0, fmt.Errorf("id=%d 的 %s 不一致，停止迁移", id, cols[i])
			}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if table == "official_menu_workspace" {
		drafts, err := menuDraftHigh(ctx, src)
		if err != nil {
			return 0, err
		}
		high = max(high, drafts)
	}
	if existing != matched {
		return 0, fmt.Errorf("目标多出 %d 行，停止迁移", existing-matched)
	}
	_, err = fmt.Fprintf(out, "%s source=%d identical=%d new=%d max_id=%d unbound=%d\n", table, matched+added, matched, added, high, unbound)
	return high, err
}
