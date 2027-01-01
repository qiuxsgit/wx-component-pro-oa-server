// Command execute-sql applies the OA image's ordered, repeatable SQL scripts in CI.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/go-sql-driver/mysql"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "OA SQL:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := mysql.NewConfig()
	cfg.Net = "tcp"
	cfg.Addr = os.Getenv("DB_ADDR")
	cfg.DBName = os.Getenv("DB_NAME")
	cfg.User = os.Getenv("DB_USER")
	cfg.Passwd = os.Getenv("DB_PASSWORD")
	if cfg.Addr == "" || cfg.DBName == "" || cfg.User == "" || cfg.Passwd == "" {
		return errors.New("缺少 OA 数据库配置")
	}
	cfg.Timeout = 5 * time.Second
	// Only bundled files are accepted. The service connection keeps single-statement mode.
	cfg.MultiStatements = true
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		return errors.New("OA 数据库配置无效")
	}
	db := sql.OpenDB(conn)
	defer db.Close() //nolint:errcheck // One-shot job.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	return runScripts("/app/sqls", func(script string) error {
		_, err := db.ExecContext(ctx, script)
		return err
	})
}

func runScripts(dir string, execute func(string) error) error {
	for _, name := range []string{"publication.sql", "fans.sql", "analytics.sql", "image-link.sql", "file-storage.sql", "draft-push.sql", "union-identity.sql", "operations.sql", "article-library.sql"} {
		script, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("读取 %s 失败", name)
		}
		if err = execute(string(script)); err != nil {
			var mysqlErr *mysql.MySQLError
			if errors.As(err, &mysqlErr) {
				return fmt.Errorf("%s 执行失败，MySQL %d", name, mysqlErr.Number)
			}
			return fmt.Errorf("%s 执行失败，请核对数据库连接和超时", name)
		}
		fmt.Printf("OA SQL %s OK\n", name)
	}
	return nil
}
