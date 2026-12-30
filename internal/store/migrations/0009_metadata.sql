-- +goose Up
-- When someone's biography and dates were last looked up; NULL until then.
ALTER TABLE people ADD COLUMN details_time INTEGER;
