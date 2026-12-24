-- +goose Up
CREATE TABLE webhooks (
    id            TEXT PRIMARY KEY,
    repo_id       TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    url           TEXT NOT NULL,
    secret        TEXT NOT NULL,              -- readable, because it signs what is sent
    events        TEXT NOT NULL,              -- groups of them, with spaces between
    created_at    INTEGER NOT NULL,
    failures      INTEGER NOT NULL DEFAULT 0, -- tries in a row
    failing_since INTEGER,
    hold_until    INTEGER NOT NULL DEFAULT 0, -- nothing is sent before
    paused_at     INTEGER                     -- after failing for days, until an owner turns it on again
) STRICT;
CREATE INDEX webhooks_repo ON webhooks(repo_id);

CREATE TABLE webhook_deliveries (
    id         TEXT PRIMARY KEY,
    webhook_id TEXT NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    event_id   INTEGER,                       -- what it tells of, so that nothing is told twice
    part       INTEGER NOT NULL DEFAULT 0,    -- an event can hold several pieces of news
    type       TEXT NOT NULL,
    body       TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0,
    next_at    INTEGER,                       -- empty when it arrived or was given up
    status     INTEGER NOT NULL DEFAULT 0,    -- of the last answer, or 0 without one
    note       TEXT NOT NULL DEFAULT '',      -- why the last try failed
    sent_at    INTEGER,                       -- the last try
    UNIQUE (webhook_id, event_id, part)
) STRICT;
CREATE INDEX webhook_deliveries_due ON webhook_deliveries(next_at) WHERE next_at IS NOT NULL;
CREATE INDEX webhook_deliveries_list ON webhook_deliveries(webhook_id, created_at);
CREATE INDEX webhook_deliveries_age ON webhook_deliveries(created_at);

-- What programs such as CI say about a commit.
CREATE TABLE checks (
    repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    commit_oid TEXT NOT NULL,
    name       TEXT NOT NULL,
    state      TEXT NOT NULL CHECK (state IN ('running', 'passed', 'failed')),
    summary    TEXT NOT NULL,
    url        TEXT NOT NULL,
    actor_id   TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (repo_id, commit_oid, name)
) STRICT, WITHOUT ROWID;
CREATE INDEX checks_age ON checks(updated_at);

-- A branch can now also ask for checks, with or without approvals.
CREATE TABLE new_rules (
    repo_id   TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    branch    TEXT NOT NULL COLLATE NOCASE, -- some disks do not tell Main from main
    approvals INTEGER NOT NULL CHECK (approvals BETWEEN 0 AND 10),
    checks    TEXT NOT NULL DEFAULT '',     -- names, one on each line
    PRIMARY KEY (repo_id, branch),
    CHECK (approvals > 0 OR checks <> '')
) STRICT, WITHOUT ROWID;
INSERT INTO new_rules (repo_id, branch, approvals) SELECT repo_id, branch, approvals FROM review_rules;
DROP TABLE review_rules;
ALTER TABLE new_rules RENAME TO review_rules;

-- +goose Down
CREATE TABLE old_rules (
    repo_id   TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    branch    TEXT NOT NULL COLLATE NOCASE,
    approvals INTEGER NOT NULL CHECK (approvals BETWEEN 1 AND 10),
    PRIMARY KEY (repo_id, branch)
) STRICT, WITHOUT ROWID;
INSERT INTO old_rules SELECT repo_id, branch, MAX(approvals, 1) FROM review_rules; -- it must not open up
DROP TABLE review_rules;
ALTER TABLE old_rules RENAME TO review_rules;
DROP TABLE checks;
DROP TABLE webhook_deliveries;
DROP TABLE webhooks;
