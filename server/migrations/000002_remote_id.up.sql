ALTER TABLE works
    ADD CONSTRAINT works_remote_id_format
    CHECK (remote_id ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$');

ALTER TABLE editions
    ALTER COLUMN remote_key DROP NOT NULL,
    ALTER COLUMN object_key DROP NOT NULL;
