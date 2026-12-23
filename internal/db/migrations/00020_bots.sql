-- +goose Up
-- Bots are accounts for programs. Each one has an owner, a person or an
-- organization. SQLite cannot change a CHECK, so the column is made again.
DROP VIEW public_orgs;
DROP VIEW repo_access;
CREATE TABLE org_ids (id TEXT PRIMARY KEY) STRICT;
INSERT INTO org_ids SELECT id FROM users WHERE kind = 'org';
ALTER TABLE users DROP COLUMN kind;
ALTER TABLE users ADD COLUMN kind TEXT NOT NULL DEFAULT 'person' CHECK (kind IN ('person', 'org', 'bot'));
UPDATE users SET kind = 'org' WHERE id IN (SELECT id FROM org_ids);
DROP TABLE org_ids;
ALTER TABLE users ADD COLUMN owner_id TEXT REFERENCES users(id) CHECK ((owner_id IS NOT NULL) = (kind = 'bot'));
CREATE INDEX users_owner ON users(owner_id) WHERE owner_id IS NOT NULL;

CREATE VIEW public_orgs AS
SELECT o.id AS id, o.username AS username, o.avatar AS avatar FROM users o
WHERE o.kind = 'org' AND o.state = 'active' AND o.verified_at IS NOT NULL
AND EXISTS (SELECT 1 FROM repos r WHERE r.owner_id = o.id AND r.state = 'active' AND r.private = 0);

-- Whether bots may change the default branch.
ALTER TABLE repos ADD COLUMN bots_merge INTEGER NOT NULL DEFAULT 0 CHECK (bots_merge IN (0, 1));

-- As before, and a bot can read and write where its owner can.
CREATE VIEW repo_access AS
SELECT r.id AS repo_id, r.owner_id AS user_id, 3 AS level FROM repos r
UNION ALL
SELECT c.repo_id AS repo_id, c.user_id AS user_id, 1 + c.can_write AS level FROM collaborators c
UNION ALL
SELECT o.id AS repo_id, m.user_id AS user_id, m.role AS level FROM members m JOIN repos o ON o.owner_id = m.org_id WHERE m.accepted_at IS NOT NULL
UNION ALL
SELECT r.id AS repo_id, b.id AS user_id, 2 AS level FROM users b JOIN repos r ON r.owner_id = b.owner_id
UNION ALL
SELECT c.repo_id AS repo_id, b.id AS user_id, 1 + c.can_write AS level FROM users b JOIN collaborators c ON c.user_id = b.owner_id
UNION ALL
SELECT r.id AS repo_id, b.id AS user_id, MIN(m.role, 2) AS level FROM users b JOIN members m ON m.user_id = b.owner_id JOIN repos r ON r.owner_id = m.org_id WHERE m.accepted_at IS NOT NULL;

-- +goose Down
DROP VIEW repo_access;
DROP VIEW public_orgs;
ALTER TABLE repos DROP COLUMN bots_merge;
UPDATE users SET state = 'suspended' WHERE kind = 'bot' AND state = 'active'; -- they would turn into people
DROP INDEX users_owner;
ALTER TABLE users DROP COLUMN owner_id;
CREATE TABLE org_ids (id TEXT PRIMARY KEY) STRICT;
INSERT INTO org_ids SELECT id FROM users WHERE kind = 'org';
ALTER TABLE users DROP COLUMN kind;
ALTER TABLE users ADD COLUMN kind TEXT NOT NULL DEFAULT 'person' CHECK (kind IN ('person', 'org'));
UPDATE users SET kind = 'org' WHERE id IN (SELECT id FROM org_ids);
DROP TABLE org_ids;
CREATE VIEW public_orgs AS
SELECT o.id AS id, o.username AS username, o.avatar AS avatar FROM users o
WHERE o.kind = 'org' AND o.state = 'active' AND o.verified_at IS NOT NULL
AND EXISTS (SELECT 1 FROM repos r WHERE r.owner_id = o.id AND r.state = 'active' AND r.private = 0);
CREATE VIEW repo_access AS
SELECT r.id AS repo_id, r.owner_id AS user_id, 3 AS level FROM repos r
UNION ALL
SELECT c.repo_id AS repo_id, c.user_id AS user_id, 1 + c.can_write AS level FROM collaborators c
UNION ALL
SELECT o.id AS repo_id, m.user_id AS user_id, m.role AS level FROM members m JOIN repos o ON o.owner_id = m.org_id WHERE m.accepted_at IS NOT NULL;
