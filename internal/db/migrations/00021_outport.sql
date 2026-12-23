-- +goose Up
-- Signs the pods that people take away. It is made once and never changes.
CREATE TABLE pod_key (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    seed BLOB NOT NULL
) STRICT;

-- Pods from other Casts that wait for their owner to choose what to keep. The
-- files are in the data folder.
CREATE TABLE pods (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL UNIQUE REFERENCES users(id),
    confirmed  INTEGER NOT NULL CHECK (confirmed IN (0, 1)), -- the Cast that made it said so
    created_at INTEGER NOT NULL
) STRICT;

-- SQLite cannot change a CHECK, so the table is made again.
CREATE TABLE fills_new (
    repo_id    TEXT PRIMARY KEY REFERENCES repos(id) ON DELETE CASCADE,
    actor_id   TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('fork', 'import', 'pod')),
    source     TEXT NOT NULL,           -- ID of a repo, an address, or a place in a pod
    state      TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'running', 'failed')),
    attempts   INTEGER NOT NULL DEFAULT 0,
    message    TEXT NOT NULL DEFAULT '', -- why it failed
    created_at INTEGER NOT NULL
) STRICT;
INSERT INTO fills_new SELECT repo_id, actor_id, kind, source, state, attempts, message, created_at FROM fills;
DROP TABLE fills;
ALTER TABLE fills_new RENAME TO fills;

-- +goose Down
CREATE TABLE fills_old (
    repo_id    TEXT PRIMARY KEY REFERENCES repos(id) ON DELETE CASCADE,
    actor_id   TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('fork', 'import')),
    source     TEXT NOT NULL,
    state      TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'running', 'failed')),
    attempts   INTEGER NOT NULL DEFAULT 0,
    message    TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
) STRICT;
INSERT INTO fills_old SELECT repo_id, actor_id, kind, source, state, attempts, message, created_at FROM fills WHERE kind <> 'pod';
DROP TABLE fills;
ALTER TABLE fills_old RENAME TO fills;
DROP TABLE pods;
DROP TABLE pod_key;
