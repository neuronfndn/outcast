-- +goose Up
-- The CVSS vector that the severity comes from, or empty if a person chose it.
ALTER TABLE advisories ADD COLUMN cvss TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE advisories DROP COLUMN cvss;
