-- +goose Up
-- A version of what is in a repo, with notes and files. The tag itself is in
-- Git, and someone may delete it there.
CREATE TABLE releases (
    id           TEXT PRIMARY KEY,
    repo_id      TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    author_id    TEXT NOT NULL,
    tag          TEXT NOT NULL,
    target       TEXT NOT NULL DEFAULT '', -- branch to make the tag from when a draft is published
    title        TEXT NOT NULL,
    notes        TEXT NOT NULL,
    early        INTEGER NOT NULL DEFAULT 0, -- a version for testing
    created_at   INTEGER NOT NULL,
    published_at INTEGER,                    -- NULL for a draft, which only people who can write see
    UNIQUE (repo_id, tag)
) STRICT;

-- The content is next to the Git data of the repo, under the same id.
CREATE TABLE release_files (
    id         TEXT PRIMARY KEY,
    release_id TEXT NOT NULL REFERENCES releases(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    size       INTEGER NOT NULL,
    sha256     TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (release_id, name)
) STRICT;

-- +goose Down
DROP TABLE release_files;
DROP TABLE releases;
