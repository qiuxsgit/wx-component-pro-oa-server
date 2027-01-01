CREATE DATABASE IF NOT EXISTS wxcp_oa CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
USE wxcp_oa;

CREATE TABLE IF NOT EXISTS oa_access_key (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    access_key VARBINARY(32) NOT NULL,
    name VARCHAR(64) NOT NULL,
    oauth BOOLEAN NOT NULL,
    jssdk BOOLEAN NOT NULL,
    callback_url VARCHAR(2048) NOT NULL,
    allowed_origins JSON NOT NULL,
    secret_enc VARCHAR(256) NOT NULL,
    ownership_binding VARBINARY(32) NOT NULL,
    expires_at DATETIME(6) NULL,
    revoked_at DATETIME(6) NULL,
    revoked_by BIGINT NULL,
    created_at DATETIME(6) NOT NULL,
    created_by BIGINT NOT NULL,
    UNIQUE KEY uk_oa_access_key (access_key),
    KEY ix_oa_access_key_scope (tenant_id, appid, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS oa_wechat_identity (
    id BIGINT NOT NULL PRIMARY KEY,
    appid VARBINARY(32) NOT NULL,
    openid VARBINARY(128) NOT NULL,
    unionid VARBINARY(128) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_oa_identity_app_open (appid, openid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 公众号运营。历史数据由 cmd/migrate-operations 从服务商只读导入。
CREATE TABLE IF NOT EXISTS official_publish_job (
    id BIGINT NOT NULL,
    tenant_id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    draft_revision CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    active_draft_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin DEFAULT NULL,
    publish_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin DEFAULT NULL,
    status VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    submitted_at DATETIME(6) NOT NULL,
    version INT UNSIGNED NOT NULL DEFAULT 0,
    payload JSON NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_official_publish_active (appid, active_draft_hash),
    UNIQUE KEY uk_official_publish_upstream (appid, publish_id),
    KEY idx_official_publish_list (tenant_id, appid, submitted_at, id),
    KEY idx_official_publish_revision (tenant_id, appid, draft_revision)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_platform_draft (
    id BIGINT NOT NULL,
    tenant_id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    articles JSON NOT NULL,
    library_meta JSON DEFAULT NULL,
    cover_uploads JSON DEFAULT NULL,
    storage_cover_uploads JSON DEFAULT NULL,
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    pushed_version BIGINT NOT NULL DEFAULT 0,
    pushed_at DATETIME(3) DEFAULT NULL,
    wechat_media_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    wechat_revision CHAR(64) NOT NULL DEFAULT '',
    wechat_state VARCHAR(32) NOT NULL DEFAULT '',
    publish_job_id BIGINT NOT NULL DEFAULT 0,
    locked TINYINT NOT NULL DEFAULT 0,
    push_error VARCHAR(255) NOT NULL DEFAULT '',
    failed_article_id VARCHAR(64) NOT NULL DEFAULT '',
    PRIMARY KEY (id),
    KEY idx_platform_draft_scope (tenant_id, appid, updated_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_draft_asset (
    id BIGINT NOT NULL,
    tenant_id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    file_id BIGINT NOT NULL DEFAULT 0,
    gfs_file_id BIGINT DEFAULT NULL,
    gfs_origin CHAR(64) DEFAULT NULL,
    content_type VARCHAR(32) NOT NULL,
    byte_size BIGINT NOT NULL,
    PRIMARY KEY (id),
    KEY idx_draft_asset_file (tenant_id, appid, file_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_draft_push (
    id BIGINT NOT NULL,
    tenant_id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    draft_id BIGINT NOT NULL,
    draft_version BIGINT NOT NULL,
    media_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    state VARCHAR(32) NOT NULL,
    started_at DATETIME(3) NOT NULL,
    articles JSON NOT NULL,
    baseline JSON NOT NULL,
    platform_articles JSON DEFAULT NULL,
    PRIMARY KEY (id),
    KEY idx_push_draft (tenant_id, appid, draft_id, started_at, id),
    KEY idx_push_uncertain (appid, started_at, state)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_draft_push_link (
    id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    media_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    tenant_id BIGINT NOT NULL,
    draft_id BIGINT NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_push_link (appid, media_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_draft_media (
    id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    gfs_origin CHAR(64) DEFAULT NULL,
    gfs_file_id BIGINT DEFAULT NULL,
    file_id BIGINT DEFAULT NULL,
    article_id VARCHAR(64) NOT NULL,
    media_value VARCHAR(1024) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_draft_media (appid, gfs_origin, gfs_file_id, article_id),
    UNIQUE KEY uk_storage_media (appid, file_id, article_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_image_job (
    id BIGINT NOT NULL,
    tenant_id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    actor_id BIGINT NOT NULL,
    draft_id BIGINT NOT NULL,
    article_id VARCHAR(64) NOT NULL,
    purpose VARCHAR(16) NOT NULL,
    request_key CHAR(36) NOT NULL,
    fingerprint CHAR(64) NOT NULL,
    state VARCHAR(16) NOT NULL,
    credit_id BIGINT NOT NULL DEFAULT 0,
    asset_id BIGINT NOT NULL DEFAULT 0,
    frozen_points BIGINT NOT NULL DEFAULT 0,
    charged_points BIGINT NOT NULL DEFAULT 0,
    billing_pending TINYINT NOT NULL DEFAULT 0,
    failure VARCHAR(255) NOT NULL DEFAULT '',
    deadline_at DATETIME(3) NOT NULL,
    settlement JSON DEFAULT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_official_image_job_request (tenant_id, actor_id, request_key),
    KEY idx_official_image_job_article (tenant_id, appid, draft_id, article_id, created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_image_job_request (
    id BIGINT NOT NULL,
    image_job_id BIGINT NOT NULL,
    prompt TEXT NOT NULL,
    width INT NOT NULL,
    height INT NOT NULL,
    quality VARCHAR(24) NOT NULL DEFAULT '',
    run_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    anchor VARCHAR(64) NOT NULL DEFAULT '',
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_official_image_job_request_job (image_job_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_image_job_input (
    id BIGINT NOT NULL,
    image_job_id BIGINT NOT NULL,
    asset_id BIGINT NOT NULL,
    sort_order INT NOT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_official_image_job_input_order (image_job_id, sort_order)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_image_job_attempt (
    id BIGINT NOT NULL,
    image_job_id BIGINT NOT NULL,
    provider_id BIGINT NOT NULL,
    provider_name VARCHAR(80) NOT NULL DEFAULT '',
    platform VARCHAR(24) NOT NULL DEFAULT '',
    model VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    model_name VARCHAR(160) NOT NULL DEFAULT '',
    base_url VARCHAR(1024) NOT NULL DEFAULT '',
    api_key_sha256 BINARY(32) NOT NULL,
    status VARCHAR(32) NOT NULL,
    lease_version BIGINT NOT NULL DEFAULT 0,
    lease_until DATETIME(3) DEFAULT NULL,
    active_job_id BIGINT NULL,
    submitted_at DATETIME(3) DEFAULT NULL,
    last_polled_at DATETIME(3) DEFAULT NULL,
    next_poll_at DATETIME(3) DEFAULT NULL,
    finished_at DATETIME(3) DEFAULT NULL,
    failure_code VARCHAR(64) NOT NULL DEFAULT '',
    failure_message VARCHAR(255) NOT NULL DEFAULT '',
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_official_image_job_attempt_active (active_job_id),
    KEY idx_official_image_job_attempt_poll (platform, status, next_poll_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_image_job_toapis (
    id BIGINT NOT NULL,
    attempt_id BIGINT NOT NULL,
    task_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NULL,
    callback_url VARCHAR(1024) NOT NULL DEFAULT '',
    toapis_status VARCHAR(32) NOT NULL DEFAULT '',
    result_url VARCHAR(2048) NOT NULL DEFAULT '',
    billing_status VARCHAR(32) NOT NULL DEFAULT '',
    billing_credits VARCHAR(64) NOT NULL DEFAULT '',
    billing_cost_usd VARCHAR(64) NOT NULL DEFAULT '',
    usage_json JSON DEFAULT NULL,
    error_code VARCHAR(64) NOT NULL DEFAULT '',
    error_message VARCHAR(255) NOT NULL DEFAULT '',
    toapis_created_at DATETIME(3) DEFAULT NULL,
    toapis_finished_at DATETIME(3) DEFAULT NULL,
    toapis_completed_at DATETIME(3) DEFAULT NULL,
    toapis_expires_at DATETIME(3) DEFAULT NULL,
    download_status VARCHAR(32) NOT NULL DEFAULT '',
    last_event_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_official_image_job_toapis_attempt (attempt_id),
    UNIQUE KEY uk_official_image_job_toapis_task (task_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_image_job_webhook_event (
    id BIGINT NOT NULL,
    platform VARCHAR(24) NOT NULL,
    provider_id BIGINT NOT NULL,
    event_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    task_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    payload JSON NOT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_official_image_webhook_event (platform,event_id),
    KEY idx_official_image_webhook_task (platform,provider_id,task_id,created_at,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_menu_workspace (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    drafts JSON NOT NULL,
    UNIQUE KEY uk_menu_workspace (tenant_id, appid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_menu_pending (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    operation JSON NOT NULL,
    UNIQUE KEY uk_menu_pending (appid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS official_reply (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    authorizer_appid VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    version INT NOT NULL,
    enabled TINYINT NOT NULL,
    rules JSON NOT NULL,
    ownership_binding VARBINARY(32) DEFAULT NULL,
    UNIQUE KEY uk_official_reply_binding (authorizer_appid, ownership_binding)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS oa_union_identity (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    binding_id BIGINT NOT NULL,
    open_appid VARBINARY(64) NOT NULL,
    openid VARBINARY(128) NOT NULL,
    unionid VARBINARY(128) NOT NULL,
    source VARCHAR(16) NOT NULL,
    conflict BOOLEAN NOT NULL DEFAULT FALSE,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE KEY uk_oa_union_identity (binding_id,openid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 仅保留当前关注关系，取关事件单独匿名统计。
CREATE TABLE IF NOT EXISTS official_fan (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    openid VARBINARY(128) NOT NULL,
    unionid VARBINARY(128) NOT NULL,
    binding_id BIGINT NULL,
    remark VARCHAR(128) NOT NULL,
    wx_remark VARCHAR(128) NOT NULL,
    scene VARCHAR(64) NOT NULL,
    followed BIGINT NOT NULL,
    UNIQUE KEY uk_fan_scope (tenant_id,appid,ownership_binding,openid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS official_fan_tag (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    wx_id VARBINARY(32) NULL,
    payload JSON NOT NULL,
    UNIQUE KEY uk_fan_wx (tenant_id,appid,ownership_binding,wx_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS official_fan_log (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    kind VARCHAR(16) NOT NULL,
    happened BIGINT NOT NULL,
    detail VARCHAR(200) NOT NULL,
    KEY ix_fan_log (tenant_id,appid,ownership_binding,kind,happened)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 现有 official_publish_job.payload 兼容无调度字段的历史快照。
CREATE TABLE IF NOT EXISTS official_mass_settings (
 id BIGINT NOT NULL PRIMARY KEY,
 tenant_id BIGINT NOT NULL,
 appid VARBINARY(32) NOT NULL,
 ownership_binding VARBINARY(64) NOT NULL,
 allow_reprint BOOLEAN NOT NULL DEFAULT FALSE,
 contacts JSON NOT NULL,
 contacts_version INT UNSIGNED NOT NULL DEFAULT 0,
 synced_fans DATE NULL,
 synced_stats DATE NULL,
 UNIQUE KEY uk_oa_settings(tenant_id,appid,ownership_binding)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS official_mass_batch (
 id BIGINT NOT NULL PRIMARY KEY,
 appid VARBINARY(32) NOT NULL,
 msg_id VARBINARY(128) NOT NULL,
 job_id BIGINT NULL,
 batch_index INT NULL,
 receipt JSON NULL,
 created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 UNIQUE KEY uk_mass_msg(appid,msg_id),
 UNIQUE KEY uk_mass_batch(job_id,batch_index)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 按北京时间缓存微信每日汇总、发表日累计快照和每日阅读/分享人数。
CREATE TABLE IF NOT EXISTS official_analytics_day (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    ref_date DATE NOT NULL,
    payload JSON NOT NULL,
    running_until DATETIME NULL,
    last_error VARCHAR(255) NOT NULL DEFAULT '',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_analytics_day (tenant_id,appid,ownership_binding,ref_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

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
