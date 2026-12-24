-- +goose Up
-- Accounts on the AT Protocol, such as those of Bluesky and Tangled, that people
-- proved to be theirs. The subject of the identity is the DID. No access to the
-- account is kept.
CREATE TABLE atproto_accounts (
    identity_id TEXT PRIMARY KEY REFERENCES identities(id) ON DELETE CASCADE,
    user_id     TEXT NOT NULL UNIQUE REFERENCES users(id),
    handle      TEXT NOT NULL DEFAULT '', -- empty while it does not lead back to the DID
    checked_at  INTEGER NOT NULL
) STRICT;
CREATE INDEX atproto_accounts_checked ON atproto_accounts(checked_at);

-- +goose Down
DROP TABLE atproto_accounts;
DELETE FROM identities WHERE type = 'atproto';
