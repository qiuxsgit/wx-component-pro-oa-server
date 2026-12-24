-- Preserve the previous columns for admin-cli preflight, verification and rollback.
-- Each ALTER is atomic on MySQL 8. A failed deployment can safely resume.
SET @ddl = IF(EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='official_draft_asset' AND column_name='file_id'
), 'SELECT 1', 'ALTER TABLE official_draft_asset
    MODIFY gfs_origin CHAR(64) DEFAULT NULL,
    MODIFY gfs_file_id BIGINT DEFAULT NULL,
    ADD COLUMN file_id BIGINT NOT NULL DEFAULT 0,
    ADD KEY idx_draft_asset_file (tenant_id, appid, file_id)');
PREPARE storage_upgrade FROM @ddl;
EXECUTE storage_upgrade;
DEALLOCATE PREPARE storage_upgrade;

-- NULL avoids collisions while legacy media rows are awaiting backfill.
SET @ddl = IF(EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='official_draft_media' AND column_name='file_id'
), 'SELECT 1', 'ALTER TABLE official_draft_media
    MODIFY gfs_origin CHAR(64) DEFAULT NULL,
    MODIFY gfs_file_id BIGINT DEFAULT NULL,
    ADD COLUMN file_id BIGINT DEFAULT NULL,
    ADD UNIQUE KEY uk_storage_media (appid, file_id, article_id)');
PREPARE storage_upgrade FROM @ddl;
EXECUTE storage_upgrade;
DEALLOCATE PREPARE storage_upgrade;

SET @ddl = IF(EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='official_platform_draft' AND column_name='storage_cover_uploads'
), 'SELECT 1', 'ALTER TABLE official_platform_draft ADD COLUMN storage_cover_uploads JSON DEFAULT NULL');
PREPARE storage_upgrade FROM @ddl;
EXECUTE storage_upgrade;
DEALLOCATE PREPARE storage_upgrade;
