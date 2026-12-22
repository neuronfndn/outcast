-- +goose Up
-- Whether a profile counts work in private repos for people who cannot see
-- them. They get one number a month, nothing else.
ALTER TABLE users ADD COLUMN show_private INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE users DROP COLUMN show_private;
