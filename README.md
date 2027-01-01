# WeChat Official Account · 公众号服务端

`wx-component-pro-oa-server` 承接公众号（订阅号、服务号）的业务规则、业务数据与接口，为 `wx-component-pro-oa-web` 提供管理能力。

| 范围 | 功能 |
| --- | --- |
| 内容管理 | 素材、平台稿、微信草稿、手机预览、立即与定时发布、分批群发及任务记录 |
| 粉丝与数据 | 粉丝、备注、标签同步、图文和群发分析 |
| 自定义菜单 | 菜单草稿、个性化菜单、发布与线上结果核对 |
| 自动回复 | 回复规则、消息匹配和回复内容生成 |
| 开放接口 | 账号访问密钥、网页授权、身份兑换和 JS-SDK 页面签名 |

## 发布、粉丝、统计、生图与文件存储升级

新库由初始化流水线使用 `sqls/init.sql`。现有 OA 库升级时，Jenkins 在集群中使用本次镜像和同一份 AEC 配置启动一次性 Job，按顺序执行 [publication.sql](sqls/publication.sql)、[fans.sql](sqls/fans.sql)、[analytics.sql](sqls/analytics.sql)、[image-link.sql](sqls/image-link.sql)、[file-storage.sql](sqls/file-storage.sql)、[draft-push.sql](sqls/draft-push.sql)、[union-identity.sql](sqls/union-identity.sql)、[operations.sql](sqls/operations.sql)、[article-library.sql](sqls/article-library.sql)。文章库通过 `official_platform_draft.library_meta` 按篇保存整理信息和个人收藏。部署顺序为 OA 数据库升级、OA 服务端、公众号工作台。文件存储脚本在草稿资产、素材映射和封面回执所在表添加文件引用列，需 OA 数据库账号具备目标库的 CREATE 和 ALTER 权限。禁止本机直连环境库或手工执行 SQL。Job 失败即停止部署，已完成的 DDL 会保留，修正后可重跑流水线。服务商先提供 `/internal/oa/task-access` 与 `/internal/oa/sync-accounts`，OA 再启动定时任务。最后更新两个工作台。切换期间避免提交运营任务。首次启动后会对符合条件的已授权账号执行粉丝与统计同步，积压的定时任务会自动执行。

所有者在微信工作台的团队角色权限中分别授予粉丝查看与管理、群发、图文删除及数据分析权限。已有公开发布权限不会自动获得群发权限。上线前需核对微信实际授权、API 群发保护及现有回调审计、网页授权身份和下游的取关数据清理边界。

## 目录结构

| 入口 | 职责 |
| --- | --- |
| [cmd/execute-sql/main.go](cmd/execute-sql/main.go) | 仅供流水线在部署前执行镜像中指定的 OA 增量 SQL，出错返回非零状态 |
| [cmd/server/main.go](cmd/server/main.go) | 装配存储、服务商客户端、HTTP 路由和图片关联 |
| [internal/httpapi/](internal/httpapi/) 与 [internal/userapi/](internal/userapi/) | 工作台会话交接、运营接口、开放接口与内部回调 |
| [internal/officialcontent/](internal/officialcontent/)、[officialmenu/](internal/officialmenu/)、[officialreply/](internal/officialreply/) | 素材和发布任务、菜单、自动回复 |
| [internal/openkey/](internal/openkey/)、[weboauth/](internal/weboauth/)、[jssdk/](internal/jssdk/) | 密钥管理、OAuth 流程、JS-SDK 签名 |
| [internal/provider/](internal/provider/) 与 [pkg/wxopen/](pkg/wxopen/) | 分别调用服务商和微信接口 |
| [sqls/init.sql](sqls/init.sql) 与 [cmd/migrate-operations/](cmd/migrate-operations/README.md) | 初始化公众号库，从已有服务商库迁移运营数据 |

## 生产滚动发布

生产 Jenkins 在配置校验和数据库升级通过后加载 [deploy-hosts.sh](scripts/deploy-hosts.sh)。每台先运行 [server.sh](scripts/server.sh) 的 stop 摘流并停止进程，再用 rsync 同步程序、控制脚本及 AEC 的 `.env` 与 `.lb.conf`。start 验证 8099 健康后回流，status 再次确认。任一步失败都会停止后续发布。

## 与服务商协作

服务商统一管理用户、登录会话、工作空间、账号授权、权限、票据和令牌，负责微信回调的验签、解密与转发。公众号服务没有独立用户体系。公众号服务接收已解密的消息并匹配规则，服务商加密回包或继续下推。

双方通过 HTTP 直连。服务商配置公众号服务地址，公众号服务配置服务商地址。两个方向都用 `accessKey` 和 `accessSecret` 鉴权。涉及用户的操作还需向服务商核验会话凭证和权限。详见工作区[服务协作约定](https://gitee.com/qiuxsgit/wx-component-pro-workspace/blob/develop/docs/oa-integration.md)。

工作台通过 `/api/oa/v1/tenants/:tid/authorizers/:appid` 下的 `/operations/tenants/:tid/…` 访问运营接口。网页授权和 JS-SDK 签名分别使用 `/oauth/*` 和 `/jssdk/sign`。OA 管理运营数据、草稿资产与文章生图关联。服务商负责授权令牌、文件签名、项目读取、图片生成和工作空间账本。服务商调用的 `/internal/oa/` 只开放内网，签名并检查重放。两个服务的路径和 nonce 前缀按方向隔离。

切换生图前暂停旧入口，核对在途任务和冻结点数，再升级服务商、OA 服务及工作台。保留旧表，不迁移旧任务。新任务只通过签名接口 `images/quote`、`images/jobs` 和 `images/jobs/query` 访问服务商，OA 不运行补偿。已生成图片在查询时按 `official_image_link` 幂等关联为草稿资产。

草稿图片预览按账号核验资产，返回禁止缓存的 302 跳转到临时公网地址。草稿详情按封面资产 ID 返回 `cover_fetch_urls`，单个封面任务交付时附带 `fetch_url`。链接缺失或失效时可通过 `GET /draft-assets/:id?use=fetch` 重新鉴权取址。封面重新裁剪需要存储端允许工作台来源跨域 GET，请在目标浏览器验证读图和 Canvas 导出。上传微信优先复用素材映射，缺少映射时按 `wechat` 用途读取原图。生产上线前核对 OA 与 Bucket 的地域、内网 DNS 和 HTTPS 连通性，内网失败不会改走公网。草稿图片先向 `POST /draft-assets/prepare` 申请表单，浏览器直传到存储，再通过 `POST /draft-assets` 确认票据和文件标识。OA 只保存平台文件 ID。

存量环境升级文件存储时，暂停文件写入、微信推送和生图任务。由两库流水线先执行增量 SQL，再由迁移流水线运行服务商 `admin-cli migrate-file-storage` 的预检、执行及核验。若同时从旧服务商库首次导入运营表，先完成 `migrate-operations`，再迁移文件引用。核验通过后协调切换两个服务及工作台，原文件仍保存在 GFS。

已有业务数据的环境先读[迁移命令](cmd/migrate-operations/README.md)。启动会核对运营表并抬高 Redis 计数器。运行镜像同时包含 `oa-server` 和手工执行的 `migrate-operations`，正常启动不会复制或清理历史数据。

独立工作台的两个地址在服务商「平台设置 → 系统设置」中维护，OA 按请求通过签名接口读取同站的两个 HTTPS 来源。通过主机限定的 OA Cookie 和签名服务接口交接会话。网页授权地址也从同一接口读取，留空时暂停发起和完成网页授权，不影响运营工作台。

## 本地开发

Go 1.25.7+。初始化 `sqls/init.sql`，从 `.env.example` 配置独立 MySQL 和 Redis，通过环境变量启动（例如 `set -a; source .env; set +a`）。不配服务商凭据时只提供 `/health`；启用密钥管理及开放接口时，须配置 `OA_ENCRYPTION_KEY`。使用网页授权前，在服务商系统设置填写「公众号网页授权地址」。签名、凭据加密和取号使用 [go.mod](go.mod) 指定版本的 `wx-component-pro-common`。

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
