-- name: PodKey :one
SELECT seed FROM pod_key;

-- name: MakePodKey :exec
INSERT INTO pod_key (id, seed) VALUES (1, ?) ON CONFLICT DO NOTHING;

-- name: PodRepos :many
-- What someone owns, or their organizations if they are an owner there.
SELECT sqlc.embed(r), o.username AS owner FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.state = 'active' AND o.state = 'active' AND NOT EXISTS (SELECT 1 FROM fills f WHERE f.repo_id = r.id)
AND (r.owner_id = sqlc.arg(user_id) OR EXISTS (SELECT 1 FROM members m WHERE m.org_id = o.id AND m.user_id = sqlc.arg(user_id) AND m.role = 3 AND m.accepted_at IS NOT NULL))
ORDER BY o.username, r.name LIMIT sqlc.arg(most);

-- name: PullData :many
SELECT data FROM pulls WHERE repo_id = ?;

-- name: PodOf :one
SELECT * FROM pods WHERE user_id = ?;

-- name: PodByID :one
SELECT * FROM pods WHERE id = ?;

-- name: AllPods :many
SELECT * FROM pods;

-- name: SavePod :exec
INSERT INTO pods (id, user_id, confirmed, created_at) VALUES (?, ?, ?, ?);

-- name: DeletePod :exec
DELETE FROM pods WHERE id = ?;

-- name: PodInUse :one
-- Whether a repo still has to be filled from it. IDs have no wildcards.
SELECT EXISTS (SELECT 1 FROM fills WHERE kind = 'pod' AND source LIKE CAST(sqlc.arg(pod_id) AS TEXT) || '/%');
