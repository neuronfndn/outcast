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

-- name: TangledForksOf :many
-- The public forks here of a repo there that someone can push to.
SELECT r.id, r.name, o.username AS owner FROM cast_forks f JOIN repos r ON r.id = f.repo_id JOIN users o ON o.id = r.owner_id
JOIN repo_access a ON a.repo_id = r.id AND a.user_id = sqlc.arg(user_id) AND a.level >= 2
WHERE f.host = 'tangled' AND f.did = sqlc.arg(did) AND r.state = 'active' AND o.state = 'active' AND r.private = 0
ORDER BY o.username, r.name LIMIT 50;

-- name: TangledFork :one
SELECT * FROM tangled_forks WHERE user_id = ? AND owner = ? AND source = ?;

-- name: SetTangledFork :exec
INSERT INTO tangled_forks (user_id, owner, source, did, knot) VALUES (?, ?, ?, ?, ?)
ON CONFLICT DO UPDATE SET did = excluded.did, knot = excluded.knot;

-- name: DropTangledFork :exec
DELETE FROM tangled_forks WHERE user_id = ? AND owner = ? AND source = ?;

-- name: JoinTangledThread :exec
INSERT INTO cast_threads (user_id, host, repo, number, title, at, did, newest) VALUES (?, 'tangled', ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: OpenTangledThread :exec
INSERT INTO cast_threads (user_id, host, repo, number, mine, fork_id, source, title, at, did, head, newest) VALUES (?, 'tangled', ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO UPDATE SET mine = 1, fork_id = excluded.fork_id, source = excluded.source, head = excluded.head;

-- name: PushedForTangled :execrows
UPDATE cast_threads SET send_at = sqlc.arg(now), tries = 0 WHERE host = 'tangled' AND fork_id = sqlc.arg(fork_id) AND source = sqlc.arg(source) AND state = 'open' AND mine = 1;

-- name: DueForTangled :many
SELECT * FROM cast_threads WHERE send_at <= sqlc.arg(now) AND host = 'tangled' ORDER BY send_at LIMIT sqlc.arg(most);

-- name: SentToTangled :exec
-- A push that came meanwhile has another time and stays due.
UPDATE cast_threads SET head = sqlc.arg(head), problem = '', tries = 0, send_at = CASE WHEN send_at = sqlc.arg(was) THEN NULL ELSE send_at END
WHERE user_id = sqlc.arg(user_id) AND host = 'tangled' AND repo = sqlc.arg(repo) AND number = sqlc.arg(number);

-- name: NotSentToTangled :exec
UPDATE cast_threads SET problem = sqlc.arg(problem), tries = tries + 1, send_at = CASE WHEN send_at = sqlc.arg(was) THEN sqlc.narg(next) ELSE send_at END
WHERE user_id = sqlc.arg(user_id) AND host = 'tangled' AND repo = sqlc.arg(repo) AND number = sqlc.arg(number);

-- name: TangledThreadsToLook :many
SELECT did, number, CAST(MIN(repo) AS TEXT) AS repo FROM cast_threads WHERE host = 'tangled' AND looked_at <= sqlc.arg(before) AND (state = 'open' OR at > sqlc.arg(since))
GROUP BY did, number ORDER BY MIN(looked_at) LIMIT sqlc.arg(most);

-- name: TangledThreadsAt :many
SELECT * FROM cast_threads WHERE host = 'tangled' AND did = ? AND number = ?;

-- name: LookedAtTangled :exec
UPDATE cast_threads SET looked_at = sqlc.arg(now) WHERE host = 'tangled' AND did = sqlc.arg(did) AND number = sqlc.arg(number);

-- name: KnowTangledThread :exec
-- What was pushed while it was closed follows when it is open again.
UPDATE cast_threads SET newest = MAX(newest, CAST(sqlc.arg(newest) AS INTEGER)), title = sqlc.arg(title), state = sqlc.arg(state),
    send_at = CASE WHEN mine = 1 AND state <> 'open' AND CAST(sqlc.arg(state) AS TEXT) = 'open' THEN sqlc.arg(now) ELSE send_at END
WHERE user_id = sqlc.arg(user_id) AND host = 'tangled' AND repo = sqlc.arg(repo) AND number = sqlc.arg(number);
