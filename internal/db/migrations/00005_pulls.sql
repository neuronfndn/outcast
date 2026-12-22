-- +goose Up
-- Which version of the pull request index a repo has. Pull request data lives
-- in Git; 0 means the tables below may be out of date and must be rebuilt.
ALTER TABLE repos ADD COLUMN pulls_index INTEGER NOT NULL DEFAULT 0;

CREATE TABLE pulls (
    repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    id         TEXT NOT NULL,           -- first commit of the object
    tip        TEXT NOT NULL,           -- last commit indexed
    number     INTEGER NOT NULL,
    state      TEXT NOT NULL,
    title      TEXT NOT NULL,
    author_id  TEXT NOT NULL,
    target     TEXT NOT NULL,
    source     TEXT NOT NULL,
    change_id  TEXT NOT NULL,
    stack_id   TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    data       TEXT NOT NULL,           -- everything, as JSON
    PRIMARY KEY (repo_id, id),
    UNIQUE (repo_id, number)
) STRICT;
CREATE INDEX pulls_state ON pulls(repo_id, state, number);
CREATE INDEX pulls_source ON pulls(repo_id, source, state);
CREATE INDEX pulls_change ON pulls(repo_id, change_id) WHERE change_id <> '';

CREATE TABLE stacks (
    repo_id TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    id      TEXT NOT NULL,
    tip     TEXT NOT NULL,
    source  TEXT NOT NULL,
    open    INTEGER NOT NULL,
    data    TEXT NOT NULL,
    PRIMARY KEY (repo_id, id)
) STRICT;
CREATE INDEX stacks_source ON stacks(repo_id, source, open);

-- Why the last push to a source branch could not be applied.
CREATE TABLE pull_problems (
    repo_id   TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    object_id TEXT NOT NULL,            -- a pull or a stack
    message   TEXT NOT NULL,
    PRIMARY KEY (repo_id, object_id)
) STRICT;

-- +goose Down
DROP TABLE pull_problems;
DROP TABLE stacks;
DROP TABLE pulls;
ALTER TABLE repos DROP COLUMN pulls_index;
