-- +goose Up
-- What happens when a push has a password or key in it.
ALTER TABLE repos ADD COLUMN secrets TEXT NOT NULL DEFAULT 'warn' CHECK (secrets IN ('off', 'warn', 'block'));

-- +goose Down
ALTER TABLE repos DROP COLUMN secrets;
