CREATE TABLE IF NOT EXISTS official_topic (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    creator_id BIGINT NOT NULL,
    title VARCHAR(1024) NOT NULL,
    notes TEXT NOT NULL,
    links JSON NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    KEY idx_topic_creator (tenant_id, creator_id, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS official_content_plan (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    topic_id BIGINT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    draft_id BIGINT NULL,
    plan_date DATE NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    UNIQUE KEY uk_plan_topic (tenant_id, topic_id, appid, ownership_binding),
    UNIQUE KEY uk_plan_draft (draft_id),
    KEY idx_plan_date (tenant_id, appid, ownership_binding, plan_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
