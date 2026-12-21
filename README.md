# WeChat Official Account · 公众号服务端

`wx-component-pro-oa-server` 承接公众号（订阅号、服务号）的业务规则、业务数据与接口，为 `wx-component-pro-oa-web` 提供管理能力。

| 范围 | 运营功能 |
| --- | --- |
| 内容管理 | 素材、平台稿、微信草稿、图文编辑与发布任务 |
| 自定义菜单 | 菜单草稿、个性化菜单、发布与线上结果核对 |
| 自动回复 | 回复规则、消息匹配和回复内容生成 |

服务商统一管理用户、登录会话、工作空间、账号授权、权限、票据和令牌，负责微信回调的验签、解密与转发。公众号服务没有独立用户体系。公众号服务接收已解密的消息并匹配规则，服务商加密回包或继续下推。

双方通过 HTTP 直连。服务商配置公众号服务地址，公众号服务配置服务商地址。两个方向都用 `accessKey` 和 `accessSecret` 鉴权。涉及用户的操作还需向服务商核验会话凭证和权限。详见工作区 `docs/oa-integration.md`。

账号路径的 `/operations/tenants/:tid/…` 直接调用 OA 业务。15 张运营表和图片任务处理在 OA，使用服务商的授权令牌、GFS 临时策略、项目读取、模型和工作空间账本。服务商调用的 `/internal/oa/` 只开放内网，签名并检查重放。两个服务的路径和 nonce 前缀按方向隔离。

已有业务数据的环境先读[迁移命令](cmd/migrate-operations/README.md)。启动会核对运营表并抬高 Redis 计数器。运行镜像同时包含 `oa-server` 和手工执行的 `migrate-operations`，正常启动不会复制或清理历史数据。

独立工作台的两个地址在服务商「平台设置 → 系统设置」中维护，OA 按请求通过签名接口读取同站的两个 HTTPS 来源。通过主机限定的 OA Cookie 和签名服务接口交接会话。网页授权地址也从同一接口读取，留空时暂停发起和完成网页授权，不影响运营工作台。

## 本地开发

Go 1.25.7+。初始化 `sqls/init.sql`，从 `.env.example` 配置独立 MySQL 和 Redis，通过环境变量启动（例如 `set -a; source .env; set +a`）。不配服务商凭据时只提供 `/health`；启用密钥管理及开放接口时，须配置 `OA_ENCRYPTION_KEY`。使用网页授权前，在服务商系统设置填写「公众号网页授权地址」。公共 Go 模块固定版本未发布时，用父仓文档的本地 Go workspace 联编，不写 `replace` 入库。

```sh
go run ./cmd/server
gofmt -l .
go vet ./...
golangci-lint run
go test ./...
go build ./...
```

集成测试使用已执行初始化 SQL 的一次性 MySQL/Redis，设置 `OA_TEST_MYSQL_DSN`（含 `parseTime=true`）和 `OA_TEST_REDIS_ADDR`，随后运行 `go test -race -tags integration ./...`；测试不请求真实微信。

## 许可证

[AGPL-3.0-only](LICENSE)
