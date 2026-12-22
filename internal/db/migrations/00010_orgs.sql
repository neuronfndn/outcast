-- +goose Up
-- Organizations share the names of users but have no way to sign in.
ALTER TABLE users ADD COLUMN kind TEXT NOT NULL DEFAULT 'person' CHECK (kind IN ('person', 'org'));

CREATE TABLE members (
    org_id      TEXT NOT NULL REFERENCES users(id),
    user_id     TEXT NOT NULL REFERENCES users(id),
    role        INTEGER NOT NULL CHECK (role IN (1, 2, 3)), -- read, write or own every repo, as in repo.Access
    invited_by  TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    accepted_at INTEGER,                                    -- NULL while it is only an invitation
    PRIMARY KEY (org_id, user_id),
    CHECK (org_id <> user_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX members_user ON members(user_id);

-- Who may do what, for every query that asks. Public repos are not in here.
CREATE VIEW repo_access AS
SELECT r.id AS repo_id, r.owner_id AS user_id, 3 AS level FROM repos r
UNION ALL
SELECT c.repo_id AS repo_id, c.user_id AS user_id, 1 + c.can_write AS level FROM collaborators c
UNION ALL
SELECT o.id AS repo_id, m.user_id AS user_id, m.role AS level FROM members m JOIN repos o ON o.owner_id = m.org_id WHERE m.accepted_at IS NOT NULL;

-- Vouches that count: from active people, and not for an organization they are in.
CREATE VIEW valid_vouches AS
SELECT v.user_id AS user_id, w.username AS by_name, v.created_at AS created_at FROM vouches v JOIN users w ON w.id = v.by_id
WHERE w.state = 'active' AND NOT EXISTS (SELECT 1 FROM members m WHERE m.org_id = v.user_id AND m.user_id = v.by_id AND m.accepted_at IS NOT NULL);

-- +goose Down
DROP VIEW valid_vouches;
DROP VIEW repo_access;
DROP TABLE members;
ALTER TABLE users DROP COLUMN kind;
