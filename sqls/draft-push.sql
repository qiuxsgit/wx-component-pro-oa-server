-- Existing pushes have only the transformed WeChat articles and cannot be matched by ID.
SET @ddl = IF(EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE()
        AND table_name='official_draft_push' AND column_name='platform_articles'
), 'SELECT 1', 'ALTER TABLE official_draft_push ADD COLUMN platform_articles JSON DEFAULT NULL');
PREPARE draft_push_upgrade FROM @ddl;
EXECUTE draft_push_upgrade;
DEALLOCATE PREPARE draft_push_upgrade;
