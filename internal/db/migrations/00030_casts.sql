-- +goose Up

-- Other Casts, once someone here opened one or an admin added it. The name is a
-- host, with a port only if it is not the usual one.
CREATE TABLE casts (
    host       TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    state      TEXT NOT NULL CHECK (state IN ('known', 'listed', 'blocked')), -- 'listed' by an admin
    added_at   INTEGER NOT NULL,
    indexed_at INTEGER,                    -- the last time its list arrived
    next_at    INTEGER NOT NULL DEFAULT 0, -- nobody asks for its list before
    failures   INTEGER NOT NULL DEFAULT 0  -- in a row
) STRICT, WITHOUT ROWID;

-- What they say is public there, to search in.
CREATE TABLE cast_repos (
    host        TEXT NOT NULL REFERENCES casts(host) ON DELETE CASCADE,
    owner       TEXT NOT NULL COLLATE NOCASE,
    name        TEXT NOT NULL COLLATE NOCASE,
    description TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    pushed_at   INTEGER,
    PRIMARY KEY (host, owner, name)
) STRICT, WITHOUT ROWID;

CREATE TABLE cast_people (
    host     TEXT NOT NULL REFERENCES casts(host) ON DELETE CASCADE,
    username TEXT NOT NULL COLLATE NOCASE,
    kind     TEXT NOT NULL CHECK (kind IN ('person', 'org', 'bot')),
    bio      TEXT NOT NULL,
    PRIMARY KEY (host, username)
) STRICT, WITHOUT ROWID;

-- Bookmarks of repos elsewhere. They stay when that Cast is forgotten.
CREATE TABLE cast_bookmarks (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    host        TEXT NOT NULL,
    owner       TEXT NOT NULL COLLATE NOCASE,
    name        TEXT NOT NULL COLLATE NOCASE,
    description TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, host, owner, name)
) STRICT, WITHOUT ROWID;

-- +goose Down
DROP TABLE cast_bookmarks;
DROP TABLE cast_people;
DROP TABLE cast_repos;
DROP TABLE casts;
