-- name: SetRepoParent :exec
UPDATE repos SET parent_id = ?, root_id = ? WHERE id = ?;

-- name: RepoLevel :one
SELECT r.private, r.state, CAST(COALESCE((SELECT MAX(a.level) FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)), 0) AS INTEGER) AS level
FROM repos r JOIN users o ON o.id = r.owner_id WHERE r.id = sqlc.arg(id) AND o.state = 'active';

-- name: VisibleNames :many
-- The slice must stay last: sqlc numbers what follows one wrongly.
SELECT r.id, o.username AS owner, r.name FROM repos r JOIN users o ON o.id = r.owner_id
WHERE (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(viewer)))
AND o.state = 'active' AND r.state = 'active' AND r.id IN (sqlc.slice(ids));

-- name: WritableRelatives :many
SELECT o.username AS owner, r.name FROM repos r JOIN users o ON o.id = r.owner_id
WHERE (r.root_id = sqlc.arg(root) OR r.id = sqlc.arg(root)) AND r.id <> sqlc.arg(repo) AND r.state = 'active' AND o.state = 'active'
AND r.id IN (SELECT a.repo_id FROM repo_access a WHERE a.user_id = sqlc.arg(user_id) AND a.level >= 2)
ORDER BY o.username, r.name LIMIT 50;

-- name: CreateFill :exec
INSERT INTO fills (repo_id, actor_id, kind, source, created_at) VALUES (?, ?, ?, ?, ?);

-- name: FillOf :one
SELECT * FROM fills WHERE repo_id = ?;

-- name: TakeFill :one
UPDATE fills SET state = 'running', attempts = attempts + 1 WHERE repo_id = (
    SELECT f.repo_id FROM fills f JOIN repos r ON r.id = f.repo_id
    WHERE f.kind = sqlc.arg(kind) AND f.state = 'waiting' AND r.state = 'active'
    AND NOT EXISTS (SELECT 1 FROM fills g JOIN repos s ON s.id = g.repo_id WHERE g.state = 'running' AND s.owner_id = r.owner_id)
    ORDER BY f.created_at LIMIT 1
) RETURNING *;

-- name: FailFill :exec
UPDATE fills SET state = 'failed', message = ? WHERE repo_id = ?;

-- name: RetryFill :execrows
UPDATE fills SET state = 'waiting', attempts = 0, message = '' WHERE repo_id = ? AND state = 'failed';

-- name: ResumeFills :exec
UPDATE fills SET state = CASE WHEN attempts < 3 THEN 'waiting' ELSE 'failed' END,
    message = CASE WHEN attempts < 3 THEN '' ELSE 'The Cast stopped three times while it worked on this.' END WHERE state = 'running';

-- name: FinishFill :exec
DELETE FROM fills WHERE repo_id = ?;

-- name: SetRepoFilled :exec
UPDATE repos SET size_bytes = sqlc.arg(size_bytes), pushed_at = sqlc.arg(now) WHERE id = sqlc.arg(id);

-- name: GrowRepo :exec
UPDATE repos SET size_bytes = size_bytes + sqlc.arg(bytes), maintained_at = MIN(maintained_at, pushed_at) WHERE id = sqlc.arg(id);

-- name: OutsideBytes :one
SELECT CAST(COALESCE(SUM(CASE WHEN user_id = sqlc.arg(user_id) THEN bytes ELSE 0 END), 0) AS INTEGER) AS own,
       CAST(COALESCE(SUM(bytes), 0) AS INTEGER) AS total FROM outside_bytes WHERE repo_id = sqlc.arg(repo_id);

-- name: AddOutsideBytes :exec
INSERT INTO outside_bytes (repo_id, user_id, bytes) VALUES (?, ?, ?)
ON CONFLICT (repo_id, user_id) DO UPDATE SET bytes = bytes + excluded.bytes;
