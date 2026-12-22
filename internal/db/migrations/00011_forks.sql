-- +goose Up
-- The repo this one was forked from. It may be gone, or hidden from whoever
-- looks at the fork.
ALTER TABLE repos ADD COLUMN parent_id TEXT NOT NULL DEFAULT '';
-- The first repo of the family. All forks of forks share it.
ALTER TABLE repos ADD COLUMN root_id TEXT NOT NULL DEFAULT '';
CREATE INDEX repos_root ON repos(root_id) WHERE root_id <> '';

-- New repos that a worker still has to fill. A row goes away when it is done.
CREATE TABLE fills (
    repo_id    TEXT PRIMARY KEY REFERENCES repos(id) ON DELETE CASCADE,
    actor_id   TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('fork', 'import')),
    source     TEXT NOT NULL,           -- ID of a repo, or an address
    state      TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'running', 'failed')),
    attempts   INTEGER NOT NULL DEFAULT 0,
    message    TEXT NOT NULL DEFAULT '', -- why it failed
    created_at INTEGER NOT NULL
) STRICT;

-- Where the source branch of a push request is; empty for the same repo.
ALTER TABLE pulls ADD COLUMN source_repo TEXT NOT NULL DEFAULT '';
ALTER TABLE stacks ADD COLUMN source_repo TEXT NOT NULL DEFAULT '';
CREATE INDEX pulls_from ON pulls(source_repo, source) WHERE source_repo <> '';
CREATE INDEX stacks_from ON stacks(source_repo, source) WHERE source_repo <> '';

-- How much people without write access have put into a repo.
CREATE TABLE outside_bytes (
    repo_id TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    bytes   INTEGER NOT NULL,
    PRIMARY KEY (repo_id, user_id)
) STRICT, WITHOUT ROWID;

-- +goose Down
DROP TABLE outside_bytes;
DROP INDEX stacks_from;
DROP INDEX pulls_from;
ALTER TABLE stacks DROP COLUMN source_repo;
ALTER TABLE pulls DROP COLUMN source_repo;
DROP TABLE fills;
DROP INDEX repos_root;
ALTER TABLE repos DROP COLUMN root_id;
ALTER TABLE repos DROP COLUMN parent_id;
