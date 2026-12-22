-- +goose Up
-- A report of a security problem. Only the reporter and people who can write
-- to the repo see it until it is published.
CREATE TABLE advisories (
    id                TEXT PRIMARY KEY,
    repo_id           TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    reporter_id       TEXT NOT NULL,
    state             TEXT NOT NULL CHECK (state IN ('open', 'closed', 'published', 'withdrawn')),
    title             TEXT NOT NULL,
    details           TEXT NOT NULL,
    severity          TEXT NOT NULL DEFAULT '' CHECK (severity IN ('', 'low', 'moderate', 'high', 'critical')),
    cve               TEXT NOT NULL DEFAULT '',
    affected          TEXT NOT NULL DEFAULT '', -- versions, in words
    fixed             TEXT NOT NULL DEFAULT '',
    introduced_commit TEXT NOT NULL DEFAULT '',
    fixed_commit      TEXT NOT NULL DEFAULT '',
    credit            INTEGER NOT NULL DEFAULT 0, -- name the reporter when it is published
    fix_repo          TEXT NOT NULL DEFAULT '',   -- private fork to work on the fix
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    published_at      INTEGER,
    withdrawn_at      INTEGER
) STRICT;
CREATE INDEX advisories_repo ON advisories(repo_id, state, updated_at);

-- What people said and did. This stays private after publishing.
CREATE TABLE advisory_notes (
    id          TEXT PRIMARY KEY,
    advisory_id TEXT NOT NULL REFERENCES advisories(id) ON DELETE CASCADE,
    actor_id    TEXT NOT NULL,
    kind        TEXT NOT NULL, -- comment, or the new state
    body        TEXT NOT NULL,
    created_at  INTEGER NOT NULL
) STRICT;
CREATE INDEX advisory_notes_advisory ON advisory_notes(advisory_id, created_at);

-- +goose Down
DROP TABLE advisory_notes;
DROP TABLE advisories;
