-- +goose Up
-- People a verified organization confirms as its own. This gives no access.
CREATE TABLE affiliates (
    org_id      TEXT NOT NULL REFERENCES users(id),
    user_id     TEXT NOT NULL REFERENCES users(id),
    title       TEXT NOT NULL,              -- such as Maintainer, or empty; never changes, as the person agreed to it
    created_at  INTEGER NOT NULL,
    accepted_at INTEGER,                    -- NULL until the person agrees
    by_name     INTEGER NOT NULL DEFAULT 0 CHECK (by_name IN (0, 1)), -- the one that stands beside their name
    PRIMARY KEY (org_id, user_id),
    CHECK (org_id <> user_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX affiliates_user ON affiliates(user_id);
CREATE UNIQUE INDEX affiliates_by_name ON affiliates(user_id) WHERE by_name = 1;

-- What a visitor without an account may know: verified organizations with a public repo.
CREATE VIEW public_orgs AS
SELECT o.id AS id, o.username AS username, o.avatar AS avatar FROM users o
WHERE o.kind = 'org' AND o.state = 'active' AND o.verified_at IS NOT NULL
AND EXISTS (SELECT 1 FROM repos r WHERE r.owner_id = o.id AND r.state = 'active' AND r.private = 0);

-- Members choose whether their profile says so. Those it was shown for keep it.
ALTER TABLE members ADD COLUMN shown INTEGER NOT NULL DEFAULT 0 CHECK (shown IN (0, 1));
UPDATE members SET shown = 1 WHERE accepted_at IS NOT NULL;

-- +goose Down
ALTER TABLE members DROP COLUMN shown;
DROP VIEW public_orgs;
DROP TABLE affiliates;
