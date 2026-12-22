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
