-- name: SetAtprotoAccess :exec
INSERT INTO atproto_access (identity_id, user_id, sealed) VALUES (?, ?, ?)
ON CONFLICT (identity_id) DO UPDATE SET sealed = excluded.sealed, synced_at = 0;

-- name: RenewAtprotoAccess :execrows
UPDATE atproto_access SET sealed = ? WHERE user_id = ?;

-- name: AtprotoAccess :one
SELECT x.sealed, x.identity_id, i.subject AS did FROM atproto_access x JOIN identities i ON i.id = x.identity_id WHERE x.user_id = ?;

-- name: HasAtprotoAccess :one
SELECT EXISTS (SELECT 1 FROM atproto_access WHERE user_id = ?);

-- name: EndAtprotoAccess :exec
DELETE FROM atproto_access WHERE user_id = ?;

-- name: StaleAtprotoAccess :many
SELECT x.user_id, i.subject AS did FROM atproto_access x JOIN identities i ON i.id = x.identity_id JOIN users u ON u.id = x.user_id
WHERE x.synced_at < ? AND u.state = 'active' ORDER BY x.synced_at LIMIT ?;

-- name: AtprotoAccessSynced :exec
UPDATE atproto_access SET synced_at = ? WHERE user_id = ?;

-- name: AddTangledMark :exec
INSERT INTO tangled_marks (user_id, kind, rkey, subject, owner, name, about, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO UPDATE SET subject = excluded.subject, owner = excluded.owner, name = excluded.name, about = excluded.about, created_at = excluded.created_at;

-- name: TangledMarks :many
SELECT * FROM tangled_marks WHERE user_id = ? ORDER BY created_at DESC, rkey;

-- name: TangledMarksOn :many
SELECT kind, rkey FROM tangled_marks WHERE user_id = ? AND subject = ?;

-- name: RemoveTangledMark :exec
DELETE FROM tangled_marks WHERE user_id = ? AND kind = ? AND rkey = ?;

-- name: ClearTangledMarks :exec
DELETE FROM tangled_marks WHERE user_id = ?;

-- name: TangledVouchers :many
-- People here who vouch for someone there, like Vouchers.
SELECT w.id, w.username, w.avatar, w.verified_at, m.created_at, CAST((SELECT COUNT(*) FROM valid_vouches x WHERE x.user_id = w.id) AS INTEGER) AS vouches
FROM tangled_marks m JOIN users w ON w.id = m.user_id
WHERE m.subject = ? AND m.kind = 'vouch' AND w.state = 'active' ORDER BY m.created_at DESC, w.username;

-- name: TangledWatched :many
SELECT DISTINCT subject FROM tangled_marks WHERE kind IN ('follow', 'vouch');

-- name: AddTangledNews :exec
INSERT INTO tangled_news (actor, kind, repo_id, handle, avatar, owner, name, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: PruneTangledNews :exec
DELETE FROM tangled_news WHERE at < ?;

-- name: TangledNews :many
SELECT * FROM tangled_news n WHERE n.at >= sqlc.arg(since)
AND EXISTS (SELECT 1 FROM tangled_marks m WHERE m.user_id = sqlc.arg(user_id) AND m.subject = n.actor AND m.kind IN ('follow', 'vouch'))
ORDER BY n.at DESC LIMIT 200;
