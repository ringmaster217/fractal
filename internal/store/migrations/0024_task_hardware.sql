-- +goose Up

-- A task whose profile has no hardware_acceleration_override takes the server's
-- setting until it is leased: the one in its spec counts only after that.
ALTER TABLE transcode_tasks ADD COLUMN hardware_from_server INTEGER NOT NULL DEFAULT 0;
