# 公众号运营数据一次性迁移

本工具由迁移流水线执行。文件存储升级新增的三列由服务商 `admin-cli migrate-file-storage` 在运营数据导入完成后统一回填。工作台开放写入前完成两阶段核验。

从服务商的 15 张 `official_*` 表导入 OA。先在 OA MySQL 执行 `sqls/init.sql`，默认建库并选择 `wxcp_oa`。旧服务商不执行此脚本。暂停两端运营写入、归属变化、发布回调处理和后台任务，排空进行中的请求后再执行。切换期间不要让两套处理器同时运行。

暂停旧生图入口、回执和定时补偿，等待同步生成结束。由有权限的维护账号在**服务商库**执行 `sqls/prepare-source.sql`，给已有活动异步任务的冻结账目补上标记。该脚本只补 JSON 标记，不改变金额。迁移命令在只读快照中核对这些账目，发现缺失或没有标记就中止。新服务商通过标记排除尚未完成的异步任务，恢复后由 OA 补偿结算。

通过环境注入配置，勿把密码写入命令行或版本库。

| 变量 | 用途 |
| --- | --- |
| `SOURCE_MYSQL_DSN` | 服务商 MySQL 驱动 DSN，库通常为 `wxcp`。仅需读取运营表、`authorizer`、`tenant` 和 `oa_credit_entry`。务必按**服务商进程本地时区**设置 `loc`，默认 UTC，上海用 `loc=Asia%2FShanghai`。这决定自动回复归属版本。 |
| `OA_MYSQL_DSN` | OA MySQL 驱动 DSN，库通常为 `wxcp_oa`。需要读取和插入权限。 |
| `REDIS_ADDR`、`REDIS_PASSWORD`、`REDIS_DB` | OA Redis，与 OA 服务一致。库号默认 0。 |
| `SOURCE_REDIS_ADDR`、`SOURCE_REDIS_PASSWORD`、`SOURCE_REDIS_DB` | 可选，源 Redis，库默认 0。在原服务商使用默认 1/1 取号时，建议配置以纳入已删除记录的历史号段。 |

从 OA 服务仓库根目录执行。

```sh
go run ./cmd/migrate-operations
go run ./cmd/migrate-operations -execute
go run ./cmd/migrate-operations
```

默认预览。检查各表 `source`、`new`、`identical`，核对失效或不再归属的回复数 `unbound`。这些记录保留，绑定为空，不能匹配。写入前按主键检查，写入后逐字段回读。已有行不同、目标多出记录或列不一致时整批回滚，不修改源库。再次预览应显示每表 `new=0`，取号 `current >= required`。

MySQL 在 Redis 之前提交。两处网络不通时，先用 `-data-only` 仅导入数据，再在可访问 OA 库和 Redis 的环境用 `-sequences-only` 校准取号。两者都要加 `-execute` 才写入。Redis 失败可重跑 `-sequences-only -execute`，只抬高 OA 计数器。若不提供源 Redis，参考 OA 库各表主键、菜单草稿 JSON 及其待发布快照中的 ID 和 OA 现有计数器。校验完成后再启用 OA 写入。新服务开始写入后，原库不再同步，回切前需另行核对和回补新数据。
