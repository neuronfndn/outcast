-- +goose Up
-- Whom an open pull request waits for or names. Like the rest of the index, it
-- is built from Git. Read it together with the access to the repo.
CREATE TABLE pull_people (
    repo_id TEXT NOT NULL,
    pull_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    reason  INTEGER NOT NULL CHECK (reason IN (1, 2, 3)), -- review requested, assigned, mentioned
    PRIMARY KEY (repo_id, pull_id, user_id, reason),
    FOREIGN KEY (repo_id, pull_id) REFERENCES pulls(repo_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX pull_people_user ON pull_people(user_id);

ALTER TABLE pulls ADD COLUMN merged_by TEXT NOT NULL DEFAULT '';
ALTER TABLE pulls ADD COLUMN merged_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX pulls_merged ON pulls(merged_by, merged_at) WHERE merged_by <> '';
CREATE INDEX pulls_updated ON pulls(repo_id, updated_at);
CREATE INDEX contributions_repo ON contributions(repo_id, authored_at);

-- What admins tell everyone who has an account.
CREATE TABLE announcements (
    id         TEXT PRIMARY KEY,
    author_id  TEXT NOT NULL,
    body       TEXT NOT NULL, -- Markdown
    pinned     INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    created_at INTEGER NOT NULL,
    edited_at  INTEGER
) STRICT;
CREATE UNIQUE INDEX announcements_pinned ON announcements(pinned) WHERE pinned = 1;

-- +goose Down
DROP TABLE announcements;
DROP INDEX contributions_repo;
DROP INDEX pulls_updated;
DROP INDEX pulls_merged;
ALTER TABLE pulls DROP COLUMN merged_at;
ALTER TABLE pulls DROP COLUMN merged_by;
DROP TABLE pull_people;
