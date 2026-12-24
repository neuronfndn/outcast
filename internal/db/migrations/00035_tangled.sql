-- +goose Up

-- What this Cast needs to act for someone in the account they linked, if they
-- allowed it. It is encrypted with a key that is in a file and in no backup.
CREATE TABLE atproto_access (
    identity_id TEXT PRIMARY KEY REFERENCES identities(id) ON DELETE CASCADE,
    user_id     TEXT NOT NULL UNIQUE REFERENCES users(id),
    sealed      BLOB NOT NULL,
    synced_at   INTEGER NOT NULL DEFAULT 0 -- when tangled_marks were last the same as in the account
) STRICT;
CREATE INDEX atproto_access_synced ON atproto_access(synced_at);

-- A copy of the public records with which people here follow, star and vouch on
-- Tangled. The records in their account are what counts.
CREATE TABLE tangled_marks (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('follow', 'star', 'vouch', 'denounce')),
    rkey       TEXT NOT NULL,
    subject    TEXT NOT NULL,            -- DID of the person or repo
    owner      TEXT NOT NULL DEFAULT '', -- handle of the person, or of the owner of the repo; empty until it is known
    name       TEXT NOT NULL DEFAULT '', -- of the repo
    about      TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, kind, rkey)
) STRICT, WITHOUT ROWID;
CREATE INDEX tangled_marks_subject ON tangled_marks(subject, kind);

-- What people did there whom someone here follows or vouches for.
CREATE TABLE tangled_news (
    actor   TEXT NOT NULL,            -- DID
    kind    TEXT NOT NULL CHECK (kind IN ('repo', 'fork', 'star')),
    repo_id TEXT NOT NULL,            -- DID
    handle  TEXT NOT NULL,            -- of the actor, or their DID
    avatar  TEXT NOT NULL DEFAULT '',
    owner   TEXT NOT NULL,            -- handle or DID
    name    TEXT NOT NULL,
    at      INTEGER NOT NULL,
    PRIMARY KEY (actor, kind, repo_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX tangled_news_at ON tangled_news(at);

-- +goose Down
DROP TABLE tangled_news;
DROP TABLE tangled_marks;
DROP TABLE atproto_access;
