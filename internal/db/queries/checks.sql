-- name: SetCheck :exec
INSERT INTO checks (repo_id, commit_oid, name, state, summary, url, actor_id, created_at, updated_at)
VALUES (sqlc.arg(repo_id), sqlc.arg(commit_oid), sqlc.arg(name), sqlc.arg(state), sqlc.arg(summary), sqlc.arg(url), sqlc.arg(actor_id), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (repo_id, commit_oid, name) DO UPDATE SET state = excluded.state, summary = excluded.summary, url = excluded.url, actor_id = excluded.actor_id, updated_at = excluded.updated_at;

-- name: Check :one
SELECT * FROM checks WHERE repo_id = ? AND commit_oid = ? AND name = ?;

-- name: CountChecks :one
SELECT COUNT(*) FROM checks WHERE repo_id = ? AND commit_oid = ?;

-- name: ChecksOf :many
-- The slice must stay last: sqlc numbers what follows one wrongly.
SELECT * FROM checks WHERE repo_id = ? AND commit_oid IN (sqlc.slice(commits)) ORDER BY name;

-- name: PruneChecks :exec
DELETE FROM checks WHERE updated_at < ?;
