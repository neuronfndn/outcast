-- +goose Up
-- A repo is due for maintenance when it was pushed to since the last run.
ALTER TABLE repos ADD COLUMN maintained_at INTEGER;
ALTER TABLE repos ADD COLUMN full_maintained_at INTEGER;
ALTER TABLE repos ADD COLUMN maintain_after INTEGER NOT NULL DEFAULT 0; -- set after a failure

-- +goose Down
ALTER TABLE repos DROP COLUMN maintain_after;
ALTER TABLE repos DROP COLUMN full_maintained_at;
ALTER TABLE repos DROP COLUMN maintained_at;
