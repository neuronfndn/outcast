-- +goose Up
-- What an advisory affects, as a JSON list. It was two lines of text before.
ALTER TABLE advisories ADD COLUMN products TEXT NOT NULL DEFAULT '[]';
UPDATE advisories SET products = json_array(json_object('ecosystem', 'Other', 'affected', affected, 'patched', fixed)) WHERE affected <> '' OR fixed <> '';
ALTER TABLE advisories DROP COLUMN affected;
ALTER TABLE advisories DROP COLUMN fixed;

-- +goose Down
ALTER TABLE advisories ADD COLUMN affected TEXT NOT NULL DEFAULT '';
ALTER TABLE advisories ADD COLUMN fixed TEXT NOT NULL DEFAULT '';
UPDATE advisories SET affected = COALESCE(json_extract(products, '$[0].affected'), ''), fixed = COALESCE(json_extract(products, '$[0].patched'), '');
ALTER TABLE advisories DROP COLUMN products;
