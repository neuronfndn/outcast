-- name: CreateRepo :exec
INSERT INTO repos (id, owner_id, name, private, state, created_at) VALUES (?, ?, ?, ?, 'creating', ?);

-- name: RepoByID :one
SELECT * FROM repos WHERE id = ?;

-- name: RepoAccess :one
SELECT sqlc.embed(r), o.username AS owner, o.avatar AS owner_avatar, o.verified_at AS owner_verified_at,
       CAST((SELECT COUNT(*) FROM vouches v JOIN users w ON w.id = v.by_id WHERE v.user_id = o.id AND w.state = 'active') AS INTEGER) AS owner_vouches,
       CAST(COALESCE((SELECT 1 + c.can_write FROM collaborators c WHERE c.repo_id = r.id AND c.user_id = sqlc.arg(user_id)), 0) AS INTEGER) AS grant_level
FROM repos r JOIN users o ON o.id = r.owner_id
WHERE o.username = sqlc.arg(owner) AND r.name = sqlc.arg(name) AND o.state = 'active' AND r.state IN ('active', 'disabled');

-- name: ListReposFor :many
SELECT sqlc.embed(r), o.username AS owner FROM repos r JOIN users o ON o.id = r.owner_id
WHERE o.state = 'active' AND r.state IN ('active', 'disabled')
AND (r.owner_id = sqlc.arg(user_id) OR r.id IN (SELECT repo_id FROM collaborators WHERE user_id = sqlc.arg(user_id)))
ORDER BY o.username, r.name;

-- name: ListAllRepos :many
SELECT sqlc.embed(r), o.username AS owner FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.state <> 'deleting' AND r.id > sqlc.arg(after) ORDER BY r.id LIMIT sqlc.arg(n);

-- name: SetRepoState :execrows
UPDATE repos SET state = sqlc.arg(state) WHERE id = sqlc.arg(id) AND state = sqlc.arg(from_state);

-- name: RenameRepo :exec
UPDATE repos SET name = ? WHERE id = ?;

-- name: SetRepoPrivate :exec
UPDATE repos SET private = ? WHERE id = ?;

-- name: MarkRepoDeleting :execrows
UPDATE repos SET state = 'deleting', name = '~' || id WHERE id = ? AND state <> 'deleting';

-- name: DeleteRepoRow :exec
DELETE FROM repos WHERE id = ? AND state = 'deleting';

-- name: OwnerUsage :one
SELECT COUNT(*) AS repos, CAST(COALESCE(SUM(size_bytes), 0) AS INTEGER) AS bytes FROM repos WHERE owner_id = ? AND state <> 'deleting';

-- name: OwnerIncoming :one
SELECT CAST(COALESCE(SUM(p.incoming), 0) AS INTEGER) FROM push_intents p JOIN repos r ON r.id = p.repo_id WHERE r.owner_id = ?;

-- name: AddRepoSize :exec
UPDATE repos SET size_bytes = size_bytes + sqlc.arg(incoming), pushed_at = sqlc.arg(pushed_at) WHERE id = sqlc.arg(id);

-- name: SetRepoSize :exec
UPDATE repos SET size_bytes = ? WHERE id = ?;

-- name: StaleCreating :many
SELECT id FROM repos WHERE state = 'creating' AND created_at < ?;

-- name: ReposOfDeletedUsers :many
SELECT r.id FROM repos r JOIN users u ON u.id = r.owner_id
WHERE u.state = 'deleted' AND u.deleted_at < ? AND r.state <> 'deleting' LIMIT 100;

-- name: SetCollaborator :exec
INSERT INTO collaborators (repo_id, user_id, can_write, created_at) VALUES (?, ?, ?, ?)
ON CONFLICT (repo_id, user_id) DO UPDATE SET can_write = excluded.can_write;

-- name: RemoveCollaborator :execrows
DELETE FROM collaborators WHERE repo_id = ? AND user_id = ?;

-- name: ListCollaborators :many
SELECT u.id, u.username, u.avatar, c.can_write FROM collaborators c JOIN users u ON u.id = c.user_id
WHERE c.repo_id = ? AND u.state <> 'deleted' ORDER BY u.username;

-- name: CreatePushIntent :exec
INSERT INTO push_intents (id, repo_id, actor_id, updates, incoming, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: TakePushIntent :one
DELETE FROM push_intents WHERE id = ? RETURNING *;

-- name: PushIntent :one
SELECT * FROM push_intents WHERE id = ?;

-- name: ListPushIntents :many
SELECT * FROM push_intents ORDER BY created_at;

-- name: DueMaintenance :one
SELECT * FROM repos
WHERE state = 'active' AND pushed_at >= COALESCE(maintained_at, 0) AND maintain_after <= sqlc.arg(now)
AND (pushed_at <= sqlc.arg(quiet_since) OR COALESCE(maintained_at, created_at) <= sqlc.arg(overdue_since))
ORDER BY pushed_at LIMIT 1;

-- name: CountDueMaintenance :one
SELECT COUNT(*) FROM repos WHERE state = 'active' AND pushed_at >= COALESCE(maintained_at, 0);

-- name: FinishMaintenance :exec
UPDATE repos SET size_bytes = sqlc.arg(size_bytes), maintained_at = sqlc.arg(maintained_at),
    full_maintained_at = COALESCE(sqlc.narg(full_at), full_maintained_at), maintain_after = 0 WHERE id = sqlc.arg(id);

-- name: DelayMaintenance :exec
UPDATE repos SET maintain_after = ? WHERE id = ?;
