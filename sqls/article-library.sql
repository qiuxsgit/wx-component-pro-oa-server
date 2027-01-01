SET @ddl = IF(EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='official_platform_draft' AND column_name='library_meta'
), 'SELECT 1', 'ALTER TABLE official_platform_draft ADD COLUMN library_meta JSON DEFAULT NULL');
PREPARE library_upgrade FROM @ddl;
EXECUTE library_upgrade;
DEALLOCATE PREPARE library_upgrade;
