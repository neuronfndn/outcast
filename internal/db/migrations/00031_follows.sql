-- +goose Up

-- Whose public work shows up on someone's home page. Only they know.
CREATE TABLE follows (
    user_id    TEXT NOT NULL REFERENCES users(id), -- who is followed
    by_id      TEXT NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, by_id),
    CHECK (user_id <> by_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX follows_by ON follows(by_id);

-- Home shows what people do whom someone follows or vouches for.
CREATE VIEW interests AS SELECT user_id, by_id FROM vouches UNION SELECT user_id, by_id FROM follows;

-- People and repos on other Casts. The name is empty for people.
CREATE TABLE cast_follows (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    host       TEXT NOT NULL,
    owner      TEXT NOT NULL COLLATE NOCASE,
    name       TEXT NOT NULL COLLATE NOCASE DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, host, owner, name)
) STRICT, WITHOUT ROWID;
CREATE INDEX cast_follows_host ON cast_follows(host);

-- What people here say about people there. A vouch that was taken back stays
-- until the other Cast knows.
CREATE TABLE cast_vouches (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, -- who vouches
    host       TEXT NOT NULL,
    username   TEXT NOT NULL,
    valid      INTEGER NOT NULL,
    changed_at INTEGER NOT NULL, -- always grows
    next_at    INTEGER,          -- when to tell the other Cast, NULL if there is nothing to tell
    tries      INTEGER NOT NULL DEFAULT 0,
    refused    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, host, username)
) STRICT, WITHOUT ROWID;
CREATE INDEX cast_vouches_person ON cast_vouches(host, username);
CREATE INDEX cast_vouches_due ON cast_vouches(next_at) WHERE next_at IS NOT NULL;

-- What people there say about people here. One that was taken back stays for a
-- while, so that an old note cannot bring it back.
CREATE TABLE guest_vouches (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, -- who is trusted
    host       TEXT NOT NULL,
    by_name    TEXT NOT NULL,
    valid      INTEGER NOT NULL,
    changed_at INTEGER NOT NULL, -- by the clock of the other Cast
    arrived_at INTEGER NOT NULL,
    hidden     INTEGER NOT NULL DEFAULT 0, -- by the one it is about
    PRIMARY KEY (user_id, host, by_name)
) STRICT, WITHOUT ROWID;

-- What this Cast has to remember of one that it exchanges notes or news with.
CREATE TABLE cast_peers (
    host    TEXT PRIMARY KEY,
    key     BLOB,                      -- it signs notes with this one
    new_key BLOB,                      -- it wants to use this one from now on, which an admin has to accept
    news_at INTEGER NOT NULL DEFAULT 0 -- nobody asks for its news before
) STRICT, WITHOUT ROWID;

CREATE TABLE cast_news (
    host   TEXT NOT NULL,
    kind   TEXT NOT NULL,
    actor  TEXT NOT NULL COLLATE NOCASE,
    avatar TEXT NOT NULL,
    type   TEXT NOT NULL, -- of the actor: person, org or bot
    repo   TEXT NOT NULL COLLATE NOCASE, -- owner/name
    number INTEGER NOT NULL,
    title  TEXT NOT NULL,
    tag    TEXT NOT NULL,
    n      INTEGER NOT NULL,
    at     INTEGER NOT NULL
) STRICT;
CREATE INDEX cast_news_host ON cast_news(host);

-- +goose Down
DROP TABLE cast_news;
DROP TABLE cast_peers;
DROP TABLE guest_vouches;
DROP TABLE cast_vouches;
DROP TABLE cast_follows;
DROP VIEW interests;
DROP TABLE follows;
