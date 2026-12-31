package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"

	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
	"gitee.com/qiuxsgit/wx-component-pro-common/secretbox"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/filestorage"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpapi"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/jssdk"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/migration"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/notification"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialmenu"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/userapi"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/weboauth"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("公众号服务退出", "reason", err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg := mysql.NewConfig()
	cfg.Net = "tcp"
	cfg.Addr = env("DB_ADDR", "127.0.0.1:3306")
	cfg.User = env("DB_USER", "wxcp_oa")
	cfg.Passwd = os.Getenv("DB_PASSWORD")
	cfg.DBName = env("DB_NAME", "wxcp_oa")
	cfg.ParseTime = true
	cfg.Timeout = 3 * time.Second
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		return errors.New("无效的 MySQL 配置")
	}
	db := sql.OpenDB(conn)
	defer db.Close() //nolint:errcheck // 退出时关闭连接池
	db.SetMaxOpenConns(20)
	db.SetConnMaxLifetime(5 * time.Minute)
	rdb, err := cache.NewRedisClient(env("REDIS_ADDR", "127.0.0.1:6379"))
	if err != nil {
		return err
	}
	defer rdb.Close() //nolint:errcheck // 退出时关闭连接池

	handler := httpapi.New(func(ctx context.Context) error {
		if err := db.PingContext(ctx); err != nil {
			return err
		}
		return rdb.Ping(ctx).Err()
	})
	address, key, secret := os.Getenv("PROVIDER_URL"), os.Getenv("PROVIDER_ACCESS_KEY"), os.Getenv("PROVIDER_ACCESS_SECRET")
	master := os.Getenv("OA_ENCRYPTION_KEY")
	if master != "" && address == "" {
		return errors.New("启用开放接口须配置服务商 PROVIDER_URL")
	}
	if address != "" || key != "" || secret != "" {
		if len(secret) < 32 {
			return errors.New("PROVIDER_ACCESS_SECRET 至少需要 32 个字符")
		}
		client, err := provider.New(address, key, secret)
		if err != nil {
			return err
		}

		if err := migration.EnsureSequences(ctx, db, rdb); err != nil {
			return fmt.Errorf("初始化运营取号: %w", err)
		}
		counter := openkey.RedisCounter{Client: rdb}
		ids := idgen.NewWithPrefix(counter, "wxcp:oa:idseq:", 1, 1)
		locks := cache.Redis{Client: rdb}
		unions := &unionidentity.Store{DB: db, IDs: ids}
		scheduler := env("OA_PUBLISH_SCHEDULER", "internal")
		if scheduler != "internal" && scheduler != "external" {
			return errors.New("OA_PUBLISH_SCHEDULER 仅支持 internal 或 external")
		}
		content := officialcontent.New(officialcontent.Deps{
			ExternalPublishing: scheduler == "external",
			Unions:             unions,
			Wx:                 wxopen.NewClient(), Profiles: client, Tokens: provider.Tokens{Client: client}, Cache: locks,
			Jobs: officialcontent.NewRepository(db, ids), Storage: filestorage.New(client),
		})
		operators := httpapi.RegisterConsole(handler, client, httpapi.WorkspaceRoutes(content, client))
		images := officialcontent.NewImageJobs(content, client)
		replies := officialreply.NewRepository(db, ids)
		menus := officialmenu.New(db, ids, content)
		business := userapi.New(userapi.Deps{Notifications: notification.Service{WX: content.Wx, Tokens: content.Tokens}, OfficialContent: content, OfficialMenu: menus, OfficialReply: replies, OfficialImages: &images, Audit: httpapi.AuditOperation})
		httpapi.RegisterOperations(operators, client, business)
		httpapi.RegisterInternal(handler, key, secret, locks, content, officialreply.Handler{Load: replies.Get, Save: replies.Save}, client, menus)
		go content.RunPublishing(ctx, client)
		if master != "" {
			box, err := secretbox.New(master)
			if err != nil {
				return errors.New("OA_ENCRYPTION_KEY 须为 32 字节十六进制主密钥")
			}
			keys := openkey.New(openkey.SQLStore{DB: db, IDs: ids}, box, counter)
			httpapi.RegisterKeys(operators, keys, client)
			httpapi.RegisterJSSDK(handler, jssdk.Service{Platform: client, Tickets: jssdk.RedisTickets{Client: rdb}, Fetch: jssdk.WeChatTicketClient(), Keys: keys}, keys)
			oauth := weboauth.New(weboauth.RedisStore{Client: rdb}, keys, client, weboauth.IdentitySQL{Unions: unions, DB: db, IDs: ids})
			httpapi.RegisterOAuth(handler, oauth, keys)
		}
	}
	server := &http.Server{
		Addr:              env("HTTP_ADDR", ":8084"),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      70 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	slog.Info("公众号服务启动", "addr", server.Addr)
	select {
	case err := <-done:
		return fmt.Errorf("监听失败: %w", err)
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
