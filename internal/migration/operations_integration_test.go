//go:build integration

package migration

import (
	"database/sql"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Keep all test data in connection-local tables. The real OA schema supplies column names/types.
func fixture(t *testing.T, legacy bool) *sql.DB {
	t.Helper()
	dsn := os.Getenv("OA_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("OA_TEST_MYSQL_DSN not set")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ParseTime = false
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	for _, table := range tables {
		columns := "*"
		if legacy && table == "official_reply" {
			columns = "id,tenant_id,authorizer_appid,version,enabled,rules"
		}
		exec(t, db, "CREATE TEMPORARY TABLE "+table+" AS SELECT "+columns+" FROM "+table+" t LIMIT 0")
		if legacy {
			switch table {
			case "official_draft_push":
				exec(t, db, "ALTER TABLE official_draft_push DROP COLUMN platform_articles")
			case "official_platform_draft":
				exec(t, db, "ALTER TABLE official_platform_draft DROP COLUMN storage_cover_uploads")
			case "official_draft_asset", "official_draft_media":
				exec(t, db, "ALTER TABLE "+table+" DROP COLUMN file_id")
			}
		}
	}
	return db
}

func exec(t *testing.T, db *sql.DB, stmt string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), stmt); err != nil {
		t.Fatal(err)
	}
}

func TestCopyOperations(t *testing.T) {
	src, dst := fixture(t, true), fixture(t, false)
	exec(t, src, "CREATE TEMPORARY TABLE oa_credit_entry (id BIGINT,tenant_id BIGINT,appid VARCHAR(32),state VARCHAR(12),stages JSON)")
	exec(t, src, "CREATE TEMPORARY TABLE tenant (id BIGINT, status INT)")
	exec(t, src, "CREATE TEMPORARY TABLE authorizer (appid VARCHAR(32), tenant_id BIGINT, account_type INT, auth_status INT, tenant_bound_at DATETIME(6), unauthorized_at DATETIME(6))")
	exec(t, src, "INSERT INTO tenant VALUES (1,1)")
	exec(t, src, `INSERT INTO authorizer VALUES
		('wx_ok',1,1,1,'2026-10-21 12:35:13.100021',NULL),
		('wx_revoked',1,1,1,'2026-10-21 12:35:13.100021','2026-10-21 12:35:13.100022')`)
	exec(t, src, "INSERT INTO official_reply VALUES (1,1,'wx_ok',2,1,'[]'),(2,1,'wx_revoked',1,1,'[]')")
	exec(t, src, `INSERT INTO official_platform_draft (id,tenant_id,appid,articles) VALUES
		(9007199254740993,1,'wx_ok','[{"id":9223372036854775806}]')`)
	exec(t, src, `INSERT INTO official_draft_asset (id,tenant_id,appid,gfs_file_id,gfs_origin,content_type,byte_size)
		VALUES (21,1,'wx_ok',9007199254740993,'source','image/png',512)`)
	exec(t, src, `INSERT INTO official_draft_media (id,appid,gfs_origin,gfs_file_id,article_id,media_value)
		VALUES (32,'wx_ok','source',9007199254740993,'','body')`)
	exec(t, src, `INSERT INTO official_image_job_attempt (id,image_job_id,provider_id,model,api_key_sha256,status)
		VALUES (12,4,5,'model',UNHEX(REPEAT('deadbeef',8)),'done')`)
	loc := time.FixedZone("UTC+8", 8*3600)
	exec(t, src, `INSERT INTO official_image_job (id,tenant_id,appid,actor_id,draft_id,article_id,purpose,request_key,fingerprint,state,deadline_at,credit_id)
 VALUES (4,1,'wx_ok',1,1,'a','body','test','test','running',NOW(),123)`)
	exec(t, src, `UPDATE official_image_job_attempt SET active_job_id=4 WHERE id=12`)
	exec(t, src, `INSERT INTO oa_credit_entry VALUES (123,1,'wx_ok','running','[{}]')`)
	if _, err := Copy(t.Context(), src, dst, loc, true, io.Discard); err == nil || !strings.Contains(err.Error(), "prepare-source") {
		t.Fatalf("unprotected hold: %v", err)
	}
	sqlBytes, err := os.ReadFile("../../sqls/prepare-source.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, src, string(sqlBytes))
	exec(t, src, `INSERT INTO official_menu_workspace VALUES(3,1,'wx_ok','[{"id":"9007199254740997"}]')`)
	for _, execute := range []bool{false, true, true} {
		ids, err := Copy(t.Context(), src, dst, loc, execute, io.Discard)
		if err != nil || ids["official_platform_draft"] != 9007199254740993 || ids["official_menu_workspace"] != 9007199254740997 {
			t.Fatalf("execute=%v high=%v err=%v", execute, ids, err)
		}
		var n int
		if err := dst.QueryRow("SELECT COUNT(*) FROM official_reply").Scan(&n); err != nil || !execute && n != 0 || execute && n != 2 {
			t.Fatalf("execute=%v reply count=%d err=%v", execute, n, err)
		}
	}
	var active string
	var revoked sql.NullString
	if err := dst.QueryRow("SELECT ownership_binding FROM official_reply WHERE id=1").Scan(&active); err != nil || active != "1792557313100021" {
		t.Fatalf("binding %q: %v", active, err)
	}
	if err := dst.QueryRow("SELECT ownership_binding FROM official_reply WHERE id=2").Scan(&revoked); err != nil || revoked.Valid {
		t.Fatalf("revoked binding %v: %v", revoked, err)
	}
	exec(t, src, "INSERT INTO official_menu_workspace VALUES (1,1,'wx_ok','[]')")
	exec(t, dst, "UPDATE official_reply SET version=3 WHERE id=1")
	if _, err := Copy(t.Context(), src, dst, loc, true, io.Discard); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("expected conflict, got %v", err)
	}
	var count int
	if err := dst.QueryRow("SELECT COUNT(*) FROM official_menu_workspace").Scan(&count); err != nil || count != 1 {
		t.Fatalf("partial insert after conflict: %d, %v", count, err)
	}
}
