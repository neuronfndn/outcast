-- +goose Up
-- Only the person who made one ever learns about it.
CREATE TABLE bookmarks (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, repo_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX bookmarks_repo ON bookmarks(repo_id); -- for deleting a repo

-- +goose Down
DROP TABLE bookmarks;
