-- +goose Up
-- Moderators handle reports, and nothing else on the admin pages.
ALTER TABLE users ADD COLUMN is_moderator INTEGER NOT NULL DEFAULT 0;

-- What people told the staff about. label, url and excerpt are copies from the
-- moment of the report: staff cannot look into private repos, and the original
-- may change.
CREATE TABLE reports (
    id          TEXT PRIMARY KEY,
    reporter_id TEXT NOT NULL REFERENCES users(id),
    kind        TEXT NOT NULL CHECK (kind IN ('user', 'repo', 'comment')),
    target      TEXT NOT NULL,            -- ID of the user, repo or comment
    repo_id     TEXT NOT NULL DEFAULT '', -- where a comment is
    subject_id  TEXT NOT NULL,            -- who is responsible for it
    label       TEXT NOT NULL,
    url         TEXT NOT NULL,
    excerpt     TEXT NOT NULL,
    reason      TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    closed_at   INTEGER,
    closed_by   TEXT NOT NULL DEFAULT '',
    outcome     TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE UNIQUE INDEX reports_once ON reports(reporter_id, kind, target) WHERE closed_at IS NULL;
CREATE INDEX reports_open ON reports(created_at) WHERE closed_at IS NULL;
CREATE INDEX reports_closed ON reports(closed_at) WHERE closed_at IS NOT NULL;

-- Comments live in Git with the repo, which belongs to its owner. Hiding one is
-- a decision of this Cast, so it is kept here.
CREATE TABLE hidden_comments (
    repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    comment_id TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (repo_id, comment_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE logo (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    hash TEXT NOT NULL,
    type TEXT NOT NULL,
    data BLOB NOT NULL
) STRICT;

-- +goose Down
DROP TABLE logo;
DROP TABLE hidden_comments;
DROP TABLE reports;
ALTER TABLE users DROP COLUMN is_moderator;
