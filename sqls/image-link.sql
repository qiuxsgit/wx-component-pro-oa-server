-- 仅保存文章关联及已完成任务的展示信息，任务执行和结算归服务商。
CREATE TABLE IF NOT EXISTS official_image_link (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    actor_id BIGINT NOT NULL,
    draft_id BIGINT NOT NULL,
    article_id VARBINARY(64) NOT NULL,
    purpose VARCHAR(16) NOT NULL,
    request_id CHAR(36) NOT NULL,
    fingerprint CHAR(64) NOT NULL,
    job_id BIGINT NOT NULL DEFAULT 0,
    asset_id BIGINT NOT NULL DEFAULT 0,
    final_state VARCHAR(16) NOT NULL DEFAULT '',
    charged_points BIGINT NOT NULL DEFAULT 0,
    billing_pending TINYINT NOT NULL DEFAULT 0,
    failure VARCHAR(255) NOT NULL DEFAULT '',
    UNIQUE KEY uk_image_link_request (tenant_id, appid, ownership_binding, actor_id, request_id),
    KEY idx_image_link_article (tenant_id, appid, ownership_binding, draft_id, article_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
