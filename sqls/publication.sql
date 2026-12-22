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
