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

SET @ddl = IF(EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='official_fan' AND column_name='binding_id'
), 'SELECT 1', 'ALTER TABLE official_fan ADD COLUMN binding_id BIGINT NULL');
PREPARE union_identity_upgrade FROM @ddl;
EXECUTE union_identity_upgrade;
DEALLOCATE PREPARE union_identity_upgrade;
