-- +goose Up
-- What happened that someone may want to know, one row for each thing it
-- happened to. Titles are not kept here, so that nobody reads one after they
-- lost access to the repo.
CREATE TABLE inbox (
    user_id  TEXT NOT NULL REFERENCES users(id),
    repo_id  TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    kind     TEXT NOT NULL CHECK (kind IN ('pull', 'release', 'alert')),
    item     TEXT NOT NULL,     -- the number of the push request, or an ID
    why      INTEGER NOT NULL,  -- the most urgent reason since it was last read
    what     TEXT NOT NULL,     -- the newest thing that happened
    actor_id TEXT NOT NULL,
    event_id INTEGER NOT NULL,  -- events can arrive twice
    at       INTEGER NOT NULL,
    read_at  INTEGER,
    PRIMARY KEY (user_id, repo_id, kind, item)
) STRICT, WITHOUT ROWID;
CREATE INDEX inbox_unread ON inbox(user_id, at) WHERE read_at IS NULL;
CREATE INDEX inbox_repo ON inbox(repo_id);

-- Someone wants to hear about a repo, or not. Owners do unless they say no.
CREATE TABLE watches (
    user_id TEXT NOT NULL REFERENCES users(id),
    repo_id TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    watched INTEGER NOT NULL CHECK (watched IN (0, 1)),
    PRIMARY KEY (user_id, repo_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX watches_repo ON watches(repo_id);

CREATE TABLE mutes (
    user_id TEXT NOT NULL REFERENCES users(id),
    repo_id TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    kind    TEXT NOT NULL,
    item    TEXT NOT NULL,
    PRIMARY KEY (user_id, repo_id, kind, item)
) STRICT, WITHOUT ROWID;
CREATE INDEX mutes_item ON mutes(repo_id, kind, item);

-- People who also want what is in their inbox by email.
CREATE TABLE inbox_mail (user_id TEXT PRIMARY KEY REFERENCES users(id)) STRICT, WITHOUT ROWID;

-- +goose Down
DROP TABLE inbox_mail;
DROP TABLE mutes;
DROP TABLE watches;
DROP TABLE inbox;
