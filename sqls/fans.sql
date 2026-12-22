-- 仅保留当前关注关系，取关事件单独匿名统计。
CREATE TABLE IF NOT EXISTS official_fan (
    id BIGINT NOT NULL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    appid VARBINARY(32) NOT NULL,
    ownership_binding VARBINARY(64) NOT NULL,
    openid VARBINARY(128) NOT NULL,
    unionid VARBINARY(128) NOT NULL,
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
