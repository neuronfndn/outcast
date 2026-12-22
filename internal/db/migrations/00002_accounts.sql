-- +goose Up
CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL COLLATE NOCASE UNIQUE,
    webauthn_id   BLOB NOT NULL UNIQUE,
    is_admin      INTEGER NOT NULL DEFAULT 0,
    state         TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'suspended', 'deleted')),
    max_repos     INTEGER,            -- NULL means the instance default
    max_bytes     INTEGER,
    created_at    INTEGER NOT NULL,
    deleted_at    INTEGER
) STRICT;

-- Ways to prove who a user is, apart from the account itself. Only 'passkey'
-- exists now; ATProto and signing keys can be added as new types.
CREATE TABLE identities (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    type       TEXT NOT NULL,
    subject    TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (type, subject)
) STRICT;
CREATE INDEX identities_user ON identities(user_id);

CREATE TABLE passkeys (
    identity_id  TEXT PRIMARY KEY REFERENCES identities(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    credential   TEXT NOT NULL,       -- JSON of webauthn.Credential
    last_used_at INTEGER
) STRICT;

CREATE TABLE recovery_codes (
    user_id TEXT NOT NULL REFERENCES users(id),
    hash    TEXT NOT NULL,
    used_at INTEGER,
    PRIMARY KEY (user_id, hash)
) STRICT;

CREATE TABLE emails (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id),
    address     TEXT NOT NULL COLLATE NOCASE,
    verified_at INTEGER,
    created_at  INTEGER NOT NULL,
    UNIQUE (user_id, address)
) STRICT;
CREATE UNIQUE INDEX emails_verified ON emails(address) WHERE verified_at IS NOT NULL;

CREATE TABLE sessions (
    hash       TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    passkey_at INTEGER NOT NULL,      -- last passkey check, 0 for none
    recovery   INTEGER NOT NULL       -- 1: may only register a new passkey
) STRICT;
CREATE INDEX sessions_user ON sessions(user_id);

-- Server side of a passkey ceremony between its begin and finish requests.
CREATE TABLE ceremonies (
    hash       TEXT PRIMARY KEY,
    kind       TEXT NOT NULL,
    user_id    TEXT REFERENCES users(id),
    data       TEXT NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE TABLE invites (
    id         TEXT PRIMARY KEY,
    hash       TEXT NOT NULL UNIQUE,
    created_by TEXT NOT NULL REFERENCES users(id),
    note       TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    revoked_at INTEGER,
    used_at    INTEGER,
    used_by    TEXT REFERENCES users(id)
) STRICT;

-- Single-use, short-lived links: 'setup', 'recovery' and 'verify-email'.
CREATE TABLE links (
    hash       TEXT PRIMARY KEY,
    kind       TEXT NOT NULL,
    user_id    TEXT REFERENCES users(id),
    email_id   TEXT REFERENCES emails(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE TABLE ssh_keys (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id),
    name         TEXT NOT NULL,
    fingerprint  TEXT NOT NULL UNIQUE,
    public_key   TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER
) STRICT;
CREATE INDEX ssh_keys_user ON ssh_keys(user_id);

CREATE TABLE access_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id),
    name         TEXT NOT NULL,
    hash         TEXT NOT NULL UNIQUE,
    scope        TEXT NOT NULL CHECK (scope IN ('repo:read', 'repo:write')),
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER,
    last_used_at INTEGER
) STRICT;
CREATE INDEX access_tokens_user ON access_tokens(user_id);

-- Names are copied so entries stay readable whatever happens to the rows.
CREATE TABLE audit_log (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_id   TEXT,
    actor_name TEXT NOT NULL,
    action     TEXT NOT NULL,
    target     TEXT NOT NULL,
    detail     TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE notices (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    body       TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX notices_user ON notices(user_id);

-- +goose Down
DROP TABLE notices;
DROP TABLE audit_log;
DROP TABLE access_tokens;
DROP TABLE ssh_keys;
DROP TABLE links;
DROP TABLE invites;
DROP TABLE ceremonies;
DROP TABLE sessions;
DROP TABLE emails;
DROP TABLE recovery_codes;
DROP TABLE passkeys;
DROP TABLE identities;
DROP TABLE users;
