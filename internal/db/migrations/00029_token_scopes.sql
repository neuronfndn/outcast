-- +goose Up
CREATE TABLE new_access_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id),
    name         TEXT NOT NULL,
    hash         TEXT NOT NULL UNIQUE,
    scope        TEXT NOT NULL CHECK (scope IN ('repo:read', 'checks:write', 'repo:write', 'repo:merge')),
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER,
    last_used_at INTEGER
) STRICT;
INSERT INTO new_access_tokens SELECT id, user_id, name, hash, scope, created_at, expires_at, last_used_at FROM access_tokens;
DROP TABLE access_tokens;
ALTER TABLE new_access_tokens RENAME TO access_tokens;
CREATE INDEX access_tokens_user ON access_tokens(user_id);

-- +goose Down
CREATE TABLE old_access_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id),
    name         TEXT NOT NULL,
    hash         TEXT NOT NULL UNIQUE,
    scope        TEXT NOT NULL CHECK (scope IN ('repo:read', 'repo:write')),
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER,
    last_used_at INTEGER
) STRICT;
INSERT INTO old_access_tokens SELECT id, user_id, name, hash,
    CASE scope WHEN 'checks:write' THEN 'repo:read' WHEN 'repo:merge' THEN 'repo:write' ELSE scope END,
    created_at, expires_at, last_used_at FROM access_tokens;
DROP TABLE access_tokens;
ALTER TABLE old_access_tokens RENAME TO access_tokens;
CREATE INDEX access_tokens_user ON access_tokens(user_id);
