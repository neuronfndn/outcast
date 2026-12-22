-- +goose Up
CREATE TABLE repos (
    id          TEXT PRIMARY KEY,          -- also names the directory on disk
    owner_id    TEXT NOT NULL REFERENCES users(id),
    name        TEXT NOT NULL COLLATE NOCASE,
    private     INTEGER NOT NULL,
    state       TEXT NOT NULL CHECK (state IN ('creating', 'active', 'disabled', 'deleting')),
    size_bytes  INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    pushed_at   INTEGER,
    UNIQUE (owner_id, name)
) STRICT;

CREATE TABLE collaborators (
    repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id),
    can_write  INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (repo_id, user_id)
) STRICT;
CREATE INDEX collaborators_user ON collaborators(user_id);

-- Written before refs move and removed with the push event. One left behind
-- means the server stopped in between; the reconciler then checks the refs.
CREATE TABLE push_intents (
    id         TEXT PRIMARY KEY,
    repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    actor_id   TEXT NOT NULL,
    updates    TEXT NOT NULL,
    incoming   INTEGER NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX push_intents_repo ON push_intents(repo_id);

-- +goose Down
DROP TABLE push_intents;
DROP TABLE collaborators;
DROP TABLE repos;
