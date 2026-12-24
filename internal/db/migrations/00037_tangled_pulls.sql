-- +goose Up

-- Forks and push requests on Tangled share these tables with those on other
-- Casts, with the host 'tangled', which no Cast can have. There, a repo is known
-- by its DID.
ALTER TABLE cast_forks ADD COLUMN did TEXT NOT NULL DEFAULT '';
ALTER TABLE cast_threads ADD COLUMN did TEXT NOT NULL DEFAULT '';
ALTER TABLE cast_threads ADD COLUMN head TEXT NOT NULL DEFAULT '';          -- the newest commit that Tangled has
ALTER TABLE cast_threads ADD COLUMN send_at INTEGER;                        -- when to send newer ones, in milliseconds
ALTER TABLE cast_threads ADD COLUMN tries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cast_threads ADD COLUMN problem TEXT NOT NULL DEFAULT '';       -- why that did not work
ALTER TABLE cast_threads ADD COLUMN looked_at INTEGER NOT NULL DEFAULT 0;   -- the last time that this Cast asked for news
ALTER TABLE cast_threads ADD COLUMN newest INTEGER NOT NULL DEFAULT 0;      -- when the newest thing happened that they know
CREATE INDEX cast_threads_send ON cast_threads(send_at) WHERE send_at IS NOT NULL;

-- Where branches of someone here go, so that Tangled can take them: the fork in
-- their own account there.
CREATE TABLE tangled_forks (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    owner   TEXT NOT NULL, -- DID of the account that was linked then
    source  TEXT NOT NULL, -- DID of the original
    did     TEXT NOT NULL,
    knot    TEXT NOT NULL,
    PRIMARY KEY (user_id, owner, source)
) STRICT, WITHOUT ROWID;

-- +goose Down
DROP TABLE tangled_forks;
DROP INDEX cast_threads_send;
ALTER TABLE cast_threads DROP COLUMN newest;
ALTER TABLE cast_threads DROP COLUMN looked_at;
ALTER TABLE cast_threads DROP COLUMN problem;
ALTER TABLE cast_threads DROP COLUMN tries;
ALTER TABLE cast_threads DROP COLUMN send_at;
ALTER TABLE cast_threads DROP COLUMN head;
ALTER TABLE cast_threads DROP COLUMN did;
ALTER TABLE cast_forks DROP COLUMN did;
