-- +goose Up
-- What lists of push requests show. Raising the version of the index fills it.
ALTER TABLE pulls ADD COLUMN comments INTEGER NOT NULL DEFAULT 0;

-- What reviewers think of the current code of open push requests. Approvals
-- of the author and of whoever pushed the code are left out.
CREATE TABLE pull_verdicts (
    repo_id TEXT NOT NULL,
    pull_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    verdict TEXT NOT NULL CHECK (verdict IN ('approve', 'request-changes')),
    PRIMARY KEY (repo_id, pull_id, user_id),
    FOREIGN KEY (repo_id, pull_id) REFERENCES pulls(repo_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

-- Files that someone ticked off while reading a push request. The repo is its
-- ID, or its full name if it is on another Cast or Tangled. The mark stands for
-- the changes in the file, so a tick ends when they are different.
CREATE TABLE viewed_files (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repo    TEXT NOT NULL,
    number  INTEGER NOT NULL,
    path    TEXT NOT NULL,
    mark    TEXT NOT NULL,
    at      INTEGER NOT NULL,
    PRIMARY KEY (user_id, repo, number, path)
) STRICT, WITHOUT ROWID;
CREATE INDEX viewed_files_at ON viewed_files(at);

-- +goose Down
DROP TABLE viewed_files;
DROP TABLE pull_verdicts;
ALTER TABLE pulls DROP COLUMN comments;
