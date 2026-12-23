-- +goose Up
-- A computer where someone signed in with a program, such as "outcast login".
CREATE TABLE machines (
    id             TEXT PRIMARY KEY,
    user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    client         TEXT NOT NULL,
    scope          TEXT NOT NULL CHECK (scope IN ('repo:read', 'repo:write')),
    -- Each renewal replaces the refresh token. If the one before it shows up
    -- after its successor was put to use, somebody has a copy.
    refresh_hash   TEXT NOT NULL UNIQUE,
    previous_hash  TEXT UNIQUE,
    renewed_at     INTEGER NOT NULL,
    in_use         INTEGER NOT NULL DEFAULT 0 CHECK (in_use IN (0, 1)),
    created_at     INTEGER NOT NULL,
    last_used_at   INTEGER,
    expires_at     INTEGER NOT NULL
) STRICT;
CREATE INDEX machines_user ON machines(user_id);

CREATE TABLE machine_tokens (
    hash       TEXT PRIMARY KEY,
    machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX machine_tokens_machine ON machine_tokens(machine_id);

-- A sign-in that is under way. hash is of the secret that the program trades
-- for tokens. user_code is what a person types when the program is on a
-- machine without a browser; it gives access to nothing.
CREATE TABLE machine_logins (
    hash         TEXT PRIMARY KEY,
    user_code    TEXT UNIQUE,
    client       TEXT NOT NULL,
    name         TEXT NOT NULL,
    scope        TEXT NOT NULL CHECK (scope IN ('repo:read', 'repo:write')),
    address      TEXT NOT NULL DEFAULT '',
    redirect_uri TEXT NOT NULL DEFAULT '',
    challenge    TEXT NOT NULL DEFAULT '',
    state        TEXT NOT NULL CHECK (state IN ('waiting', 'allowed', 'denied', 'used')),
    user_id      TEXT REFERENCES users(id) ON DELETE CASCADE,
    machine_id   TEXT REFERENCES machines(id) ON DELETE SET NULL,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX machine_logins_user ON machine_logins(user_id);
CREATE INDEX machine_logins_machine ON machine_logins(machine_id);

-- +goose Down
DROP TABLE machine_logins;
DROP TABLE machine_tokens;
DROP TABLE machines;
