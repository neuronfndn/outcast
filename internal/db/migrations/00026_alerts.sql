-- +goose Up
-- Which packages the default branch of a repo uses. Built from Git.
CREATE TABLE packages (
    repo_id   TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    ecosystem TEXT NOT NULL,
    name      TEXT NOT NULL,
    version   TEXT NOT NULL,
    file      TEXT NOT NULL,
    PRIMARY KEY (repo_id, ecosystem, name, version)
) STRICT, WITHOUT ROWID;
CREATE INDEX packages_name ON packages(ecosystem, name);

CREATE TABLE package_scans (
    repo_id TEXT PRIMARY KEY REFERENCES repos(id) ON DELETE CASCADE,
    tip     TEXT NOT NULL, -- the commit that was read
    sum     TEXT NOT NULL  -- of the packages it had
) STRICT, WITHOUT ROWID;

-- What published advisories name, to find it by package.
CREATE TABLE advisory_products (
    advisory_id TEXT NOT NULL REFERENCES advisories(id) ON DELETE CASCADE,
    ecosystem   TEXT NOT NULL,
    name        TEXT NOT NULL,
    PRIMARY KEY (advisory_id, ecosystem, name)
) STRICT, WITHOUT ROWID;
CREATE INDEX advisory_products_name ON advisory_products(ecosystem, name);

-- Repos that use something with a published problem.
CREATE TABLE alerts (
    repo_id      TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    advisory_id  TEXT NOT NULL REFERENCES advisories(id) ON DELETE CASCADE,
    package      TEXT NOT NULL,
    version      TEXT NOT NULL,
    file         TEXT NOT NULL,
    patched      TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    dismissed_at INTEGER,
    PRIMARY KEY (repo_id, advisory_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX alerts_advisory ON alerts(advisory_id);

-- Look at everything that is there already, in the background.
INSERT INTO events (type, repo_id, payload, created_at) SELECT 'repo.scan', id, 'null', unixepoch() FROM repos WHERE state = 'active' AND pushed_at IS NOT NULL;
INSERT INTO events (type, repo_id, payload, created_at) SELECT 'advisory.changed', repo_id, json_object('id', id), unixepoch() FROM advisories WHERE state = 'published';

-- +goose Down
DROP TABLE alerts;
DROP TABLE advisory_products;
DROP TABLE package_scans;
DROP TABLE packages;
