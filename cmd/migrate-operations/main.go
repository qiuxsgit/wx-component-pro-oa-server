package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/migration"
	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		var dbErr *mysql.MySQLError
		if errors.As(err, &dbErr) {
			// MySQL errors may include row data or credentials.
			fmt.Fprintf(os.Stderr, "迁移失败，MySQL 错误码 %d\n", dbErr.Number)
		} else {
			fmt.Fprintln(os.Stderr, "迁移失败", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	execute := flag.Bool("execute", false, "实际写入，默认只预览")
	dataOnly := flag.Bool("data-only", false, "仅复制数据，不访问 Redis")
	seqOnly := flag.Bool("sequences-only", false, "仅根据 OA 库校准 Redis 取号")
	flag.Parse()
	if flag.NArg() > 0 || (*seqOnly && *dataOnly) {
		return errors.New("参数无效，见 -help")
	}
	if !*execute {
		fmt.Println("DRY RUN")
	}
	target, dst, err := connect("OA_MYSQL_DSN")
	if err != nil {
		return err
	}
	defer target.Close() //nolint:errcheck // process exit
	var planned map[string]int64
	var rdb, old *redis.Client
	if !*dataOnly {
		if os.Getenv("REDIS_ADDR") == "" {
			return errors.New("请配置 OA REDIS_ADDR 或指定 -data-only")
		}
		rdb, err = cache.NewRedisClient(os.Getenv("REDIS_ADDR"))
		if err != nil {
			return err
		}
		defer rdb.Close() //nolint:errcheck // process exit
		if addr := os.Getenv("SOURCE_REDIS_ADDR"); addr != "" {
			var db int
			if value := os.Getenv("SOURCE_REDIS_DB"); value != "" {
				db, err = strconv.Atoi(value)
				if err != nil {
					return errors.New("SOURCE_REDIS_DB 无效")
				}
			}
			old = redis.NewClient(&redis.Options{Addr: addr, Password: os.Getenv("SOURCE_REDIS_PASSWORD"), DB: db})
			defer old.Close() //nolint:errcheck // process exit
		}
	}
	if !*seqOnly {
		source, src, err := connect("SOURCE_MYSQL_DSN")
		if err != nil {
			return err
		}
		defer source.Close() //nolint:errcheck // process exit
		if src.DBName == dst.DBName {
			return errors.New("源库与目标库须使用不同库名")
		}
		fmt.Println("source loc =", src.Loc)
		planned, err = migration.Copy(ctx, source, target, src.Loc, *execute, os.Stdout)
		if err != nil {
			return err
		}
		if *execute {
			fmt.Println("数据已提交，启用 OA 写入前需完成 Redis 取号校准")
		}
	}
	if *dataOnly {
		return nil
	}
	return migration.Sequences(ctx, target, rdb, old, planned, *execute, os.Stdout)
}

func connect(name string) (*sql.DB, *mysql.Config, error) {
	cfg, err := mysql.ParseDSN(os.Getenv(name))
	if err != nil || cfg.DBName == "" {
		return nil, nil, fmt.Errorf("%s 无效", name)
	}
	cfg.ParseTime = false
	cfg.Timeout = 5 * time.Second
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("%s 无效", name)
	}
	return sql.OpenDB(conn), cfg, nil
}
