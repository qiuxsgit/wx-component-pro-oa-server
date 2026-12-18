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
