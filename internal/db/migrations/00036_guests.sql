-- +goose Up

-- Whether people of other Casts can take part in a public repo.
ALTER TABLE repos ADD COLUMN guests INTEGER NOT NULL DEFAULT 1 CHECK (guests IN (0, 1));

-- Who cannot take part in the repos of an owner. The name is empty for
-- everyone on that Cast.
CREATE TABLE guest_blocks (
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    host       TEXT NOT NULL,
    name       TEXT NOT NULL COLLATE NOCASE DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (owner_id, host, name)
) STRICT, WITHOUT ROWID;

-- Repos here that are forks of one on another Cast.
CREATE TABLE cast_forks (
    repo_id TEXT PRIMARY KEY REFERENCES repos(id) ON DELETE CASCADE,
    host    TEXT NOT NULL,
    owner   TEXT NOT NULL COLLATE NOCASE,
    name    TEXT NOT NULL COLLATE NOCASE
) STRICT, WITHOUT ROWID;
CREATE INDEX cast_forks_of ON cast_forks(host, owner, name);

-- Push requests on other Casts that someone here takes part in. Only about
-- these does the other Cast send news, which are kept here for the inbox.
CREATE TABLE cast_threads (
    user_id  TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    host     TEXT NOT NULL,
    repo     TEXT NOT NULL COLLATE NOCASE, -- owner/name
    number   INTEGER NOT NULL,
    mine     INTEGER NOT NULL DEFAULT 0,   -- they opened it
    fork_id  TEXT NOT NULL DEFAULT '',     -- the repo here that it comes from
    source   TEXT NOT NULL DEFAULT '',     -- the branch there
    title    TEXT NOT NULL DEFAULT '',
    state    TEXT NOT NULL DEFAULT 'open',
    muted    INTEGER NOT NULL DEFAULT 0,
    what     TEXT NOT NULL DEFAULT '',     -- the newest news, empty without any
    actor    TEXT NOT NULL DEFAULT '',     -- who did that, like sam@b.example
    at       INTEGER NOT NULL,
    read_at  INTEGER,
    PRIMARY KEY (user_id, host, repo, number)
) STRICT, WITHOUT ROWID;
CREATE INDEX cast_threads_fork ON cast_threads(fork_id, source) WHERE fork_id <> '';

-- Notes that another Cast has not taken yet.
CREATE TABLE cast_outbox (
    id      INTEGER PRIMARY KEY,
    host    TEXT NOT NULL,
    note    TEXT NOT NULL,
    next_at INTEGER NOT NULL,
    tries   INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX cast_outbox_due ON cast_outbox(next_at);

-- +goose Down
DROP TABLE cast_outbox;
DROP TABLE cast_threads;
DROP TABLE cast_forks;
DROP TABLE guest_blocks;
ALTER TABLE repos DROP COLUMN guests;
