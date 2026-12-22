-- +goose Up
-- What people say about themselves. Links are separated by line breaks.
ALTER TABLE users ADD COLUMN pronouns TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN bio TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN location TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN links TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN avatar TEXT NOT NULL DEFAULT ''; -- hash of the picture, or empty

-- Pictures are small: the server scales and encodes them itself.
CREATE TABLE avatars (
    user_id TEXT PRIMARY KEY REFERENCES users(id),
    hash    TEXT NOT NULL UNIQUE,
    type    TEXT NOT NULL,
    data    BLOB NOT NULL
) STRICT;

ALTER TABLE repos ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE repos ADD COLUMN language TEXT NOT NULL DEFAULT ''; -- of most files on the default branch
ALTER TABLE repos ADD COLUMN pinned_at INTEGER;                 -- on the profile of the owner

ALTER TABLE pulls ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
UPDATE pulls SET created_at = COALESCE(json_extract(data, '$.Created'), 0);
CREATE INDEX pulls_author ON pulls(author_id, created_at);

-- One row for each commit that someone wrote and pushed. The key stays the same
-- when a commit is rebased or merged, so it counts once.
CREATE TABLE contributions (
    repo_id     TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    key         TEXT NOT NULL,
    user_id     TEXT NOT NULL REFERENCES users(id),
    authored_at INTEGER NOT NULL,
    PRIMARY KEY (repo_id, key)
) STRICT, WITHOUT ROWID;
CREATE INDEX contributions_user ON contributions(user_id, authored_at);

-- +goose Down
DROP TABLE contributions;
DROP INDEX pulls_author;
ALTER TABLE pulls DROP COLUMN created_at;
ALTER TABLE repos DROP COLUMN pinned_at;
ALTER TABLE repos DROP COLUMN language;
ALTER TABLE repos DROP COLUMN description;
DROP TABLE avatars;
ALTER TABLE users DROP COLUMN avatar;
ALTER TABLE users DROP COLUMN links;
ALTER TABLE users DROP COLUMN location;
ALTER TABLE users DROP COLUMN bio;
ALTER TABLE users DROP COLUMN pronouns;
