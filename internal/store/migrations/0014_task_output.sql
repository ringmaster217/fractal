-- +goose Up
-- The lease whose uploads were put into place, and what they came to.
ALTER TABLE transcode_tasks ADD COLUMN finalized_lease TEXT NOT NULL DEFAULT '';
ALTER TABLE transcode_tasks ADD COLUMN output_files INTEGER NOT NULL DEFAULT 0;
ALTER TABLE transcode_tasks ADD COLUMN output_bytes INTEGER NOT NULL DEFAULT 0;
