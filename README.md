# WeChat Official Account · 公众号服务端

`wx-component-pro-oa-server` 承接公众号（订阅号、服务号）的业务规则、业务数据与接口，为 `wx-component-pro-oa-web` 提供管理能力。

| 范围 | 运营功能 |
| --- | --- |
| 内容管理 | 素材、平台稿、微信草稿、图文编辑与发布任务 |
| 自定义菜单 | 菜单草稿、个性化菜单、发布与线上结果核对 |
| 自动回复 | 回复规则、消息匹配和回复内容生成 |

服务商统一管理用户、登录会话、工作空间、账号授权、权限、票据和令牌，负责微信回调的验签、解密与转发。公众号服务没有独立用户体系。自动回复规则和匹配由原服务商处理，避免重复回包。

双方通过 HTTP 直连。服务商配置公众号服务地址，公众号服务配置服务商地址。两个方向都用 `accessKey` 和 `accessSecret` 鉴权。涉及用户的操作还需向服务商核验会话凭证和权限。详见工作区 `docs/oa-integration.md`。

运营端在账号路径的 `/operations/tenants/:tid/…` 访问内容、菜单、自动回复及必要的只读依赖。OA 核验会话和账号后，通过签名的 `POST /api/v1/internal/oa/operations` 调用服务商原有处理器，复用审计、权限校验和业务数据。文件分段响应和 AI 事件流原样返回。开放接口访问密钥、微信网页授权及身份兑换、JS-SDK 签名由 OA 独立处理。详见工作区 `docs/oa-deployment.md` 与 `docs/oa-web-authorization.md`。

独立工作台的两个地址在服务商「平台设置 → 系统设置」中维护，OA 按请求通过签名接口读取同站的两个 HTTPS 来源。通过主机限定的 OA Cookie 和签名服务接口交接会话。`OA_AUTH_ORIGIN` 仍仅用于微信网页授权。

## 本地开发

Go 1.25.7+。初始化 `sqls/init.sql`，从 `.env.example` 配置独立 MySQL 和 Redis，通过环境变量启动（例如 `set -a; source .env; set +a`）。不配服务商凭据时只提供 `/health`；启用密钥管理及开放接口时，须同时配置 `OA_ENCRYPTION_KEY` 和 `OA_AUTH_ORIGIN`。公共 Go 模块固定版本未发布时，用父仓文档的本地 Go workspace 联编，不写 `replace` 入库。

```sh
go run ./cmd/server
gofmt -l .
go vet ./...
golangci-lint run
go test ./...
go build ./...
```

集成测试使用已执行初始化 SQL 的一次性 MySQL/Redis，设置 `OA_TEST_MYSQL_DSN`（含 `parseTime=true`）和 `OA_TEST_REDIS_ADDR`，随后运行 `go test -race -tags integration ./...`；测试不请求真实微信。
