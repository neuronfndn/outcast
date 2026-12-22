-- +goose Up
-- What people are proud of, on their profile. A card for a repo or a merged
-- push request only refers to it, so that whether someone may see it is
-- decided anew each time. A pull has no foreign key, as its row is an index
-- that can be rebuilt.
CREATE TABLE showcase (
    id       TEXT PRIMARY KEY,
    user_id  TEXT NOT NULL REFERENCES users(id),
    position INTEGER NOT NULL,
    kind     TEXT NOT NULL CHECK (kind IN ('repo', 'pull', 'cve', 'link')),
    repo_id  TEXT REFERENCES repos(id) ON DELETE CASCADE,
    pull_id  TEXT NOT NULL DEFAULT '',
    title    TEXT NOT NULL DEFAULT '',
    about    TEXT NOT NULL DEFAULT '',
    url      TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX showcase_user ON showcase(user_id, position);
CREATE INDEX showcase_repo ON showcase(repo_id);

INSERT INTO showcase (id, user_id, position, kind, repo_id)
SELECT lower(hex(randomblob(16))), owner_id, ROW_NUMBER() OVER (PARTITION BY owner_id ORDER BY pinned_at, name), 'repo', id
FROM repos WHERE pinned_at IS NOT NULL;
ALTER TABLE repos DROP COLUMN pinned_at;

-- +goose Down
ALTER TABLE repos ADD COLUMN pinned_at INTEGER;
UPDATE repos SET pinned_at = (SELECT s.position FROM showcase s WHERE s.kind = 'repo' AND s.repo_id = repos.id);
DROP TABLE showcase;
