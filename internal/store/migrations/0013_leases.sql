-- +goose Up
-- When the current or last lease was given, and how often it was extended.
ALTER TABLE transcode_tasks ADD COLUMN lease_time INTEGER;
ALTER TABLE transcode_tasks ADD COLUMN lease_extensions INTEGER NOT NULL DEFAULT 0;
CREATE INDEX transcode_tasks_lease ON transcode_tasks (lease_id) WHERE lease_id != '';
