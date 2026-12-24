-- +goose Up
-- What a linked account shows of itself. The picture is a small copy; its name
-- is the content identifier (CID) of the original.
ALTER TABLE atproto_accounts ADD COLUMN name TEXT NOT NULL DEFAULT '';
ALTER TABLE atproto_accounts ADD COLUMN picture TEXT NOT NULL DEFAULT '';
ALTER TABLE atproto_accounts ADD COLUMN picture_type TEXT NOT NULL DEFAULT '';
ALTER TABLE atproto_accounts ADD COLUMN picture_data BLOB;

-- +goose Down
ALTER TABLE atproto_accounts DROP COLUMN picture_data;
ALTER TABLE atproto_accounts DROP COLUMN picture_type;
ALTER TABLE atproto_accounts DROP COLUMN picture;
ALTER TABLE atproto_accounts DROP COLUMN name;
