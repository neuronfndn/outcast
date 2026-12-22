-- +goose Up
-- Branches that only change through push requests with enough approvals.
CREATE TABLE review_rules (
    repo_id   TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    branch    TEXT NOT NULL COLLATE NOCASE, -- some disks do not tell Main from main
    approvals INTEGER NOT NULL CHECK (approvals BETWEEN 1 AND 10),
    PRIMARY KEY (repo_id, branch)
) STRICT, WITHOUT ROWID;

-- +goose Down
DROP TABLE review_rules;
