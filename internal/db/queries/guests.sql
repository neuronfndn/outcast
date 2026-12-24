-- name: SetRepoGuests :exec
UPDATE repos SET guests = ? WHERE id = ?;

-- name: GuestBlocked :one
SELECT EXISTS (SELECT 1 FROM guest_blocks WHERE owner_id = sqlc.arg(owner_id) AND host = sqlc.arg(host) AND name IN ('', sqlc.arg(name)));

-- name: GuestBlocks :many
SELECT * FROM guest_blocks WHERE owner_id = ? ORDER BY host, name;

-- name: CountGuestBlocks :one
SELECT COUNT(*) FROM guest_blocks WHERE owner_id = ?;

-- name: BlockGuest :exec
INSERT INTO guest_blocks (owner_id, host, name, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: UnblockGuest :exec
DELETE FROM guest_blocks WHERE owner_id = ? AND host = ? AND name = ?;

-- name: ClearGuestBlocks :exec
DELETE FROM guest_blocks WHERE owner_id = ?;

-- name: AddCastFork :exec
INSERT INTO cast_forks (repo_id, host, owner, name, did) VALUES (?, ?, ?, ?, ?);

-- name: CastForkOf :one
SELECT * FROM cast_forks WHERE repo_id = ?;

-- name: CastForksOf :many
-- The public forks of a repo elsewhere that someone can push to.
SELECT r.id, r.name, o.username AS owner FROM cast_forks f JOIN repos r ON r.id = f.repo_id JOIN users o ON o.id = r.owner_id
JOIN repo_access a ON a.repo_id = r.id AND a.user_id = sqlc.arg(user_id) AND a.level >= 2
WHERE f.host = sqlc.arg(host) AND f.owner = sqlc.arg(owner) AND f.name = sqlc.arg(name) AND r.state = 'active' AND o.state = 'active' AND r.private = 0
ORDER BY o.username, r.name LIMIT 50;

-- name: JoinCastThread :exec
INSERT INTO cast_threads (user_id, host, repo, number, title, at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: OpenCastThread :exec
INSERT INTO cast_threads (user_id, host, repo, number, mine, fork_id, source, title, at) VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)
ON CONFLICT DO UPDATE SET mine = 1, fork_id = excluded.fork_id, source = excluded.source;

-- name: CountCastThreads :one
SELECT COUNT(*) FROM cast_threads WHERE user_id = ?;

-- name: CastThread :one
SELECT * FROM cast_threads WHERE user_id = ? AND host = ? AND repo = ? AND number = ?;

-- name: CastThreadsFrom :many
SELECT * FROM cast_threads WHERE fork_id = ? AND source = ? AND state = 'open' AND host <> 'tangled';

-- name: MyCastThreads :many
SELECT * FROM cast_threads WHERE user_id = sqlc.arg(user_id) AND mine = 1 AND state = 'open'
AND CASE host WHEN 'tangled' THEN CAST(sqlc.arg(tangled) AS INTEGER) ELSE CAST(sqlc.arg(casts) AS INTEGER) END = 1
AND NOT EXISTS (SELECT 1 FROM casts c WHERE c.host = cast_threads.host AND c.state = 'blocked') ORDER BY at DESC LIMIT sqlc.arg(most);

-- name: CastThreadNews :execrows
UPDATE cast_threads SET what = CASE WHEN muted = 1 THEN what ELSE sqlc.arg(what) END, actor = sqlc.arg(actor), title = sqlc.arg(title), state = sqlc.arg(state),
    read_at = CASE WHEN muted = 1 THEN read_at ELSE NULL END, at = sqlc.arg(at)
WHERE user_id = sqlc.arg(user_id) AND host = sqlc.arg(host) AND repo = sqlc.arg(repo) AND number = sqlc.arg(number);

-- name: SeeCastThread :exec
UPDATE cast_threads SET read_at = sqlc.arg(now) WHERE user_id = sqlc.arg(user_id) AND host = sqlc.arg(host) AND repo = sqlc.arg(repo) AND number = sqlc.arg(number) AND read_at IS NULL;

-- name: SeeCastThreads :exec
UPDATE cast_threads SET read_at = sqlc.arg(now) WHERE user_id = sqlc.arg(user_id) AND read_at IS NULL AND at <= sqlc.arg(until);

-- name: MuteCastThread :exec
UPDATE cast_threads SET muted = sqlc.arg(muted) WHERE user_id = sqlc.arg(user_id) AND host = sqlc.arg(host) AND repo = sqlc.arg(repo) AND number = sqlc.arg(number);

-- name: CastInbox :many
SELECT * FROM cast_threads WHERE user_id = sqlc.arg(user_id) AND what <> '' AND (read_at IS NULL OR CAST(sqlc.arg(everything) AS INTEGER) = 1)
AND CASE host WHEN 'tangled' THEN CAST(sqlc.arg(tangled) AS INTEGER) ELSE CAST(sqlc.arg(casts) AS INTEGER) END = 1
AND NOT EXISTS (SELECT 1 FROM casts c WHERE c.host = cast_threads.host AND c.state = 'blocked')
ORDER BY at DESC LIMIT sqlc.arg(most);

-- name: CountCastUnread :one
SELECT COUNT(*) FROM cast_threads WHERE user_id = sqlc.arg(user_id) AND what <> '' AND read_at IS NULL
AND CASE host WHEN 'tangled' THEN CAST(sqlc.arg(tangled) AS INTEGER) ELSE CAST(sqlc.arg(casts) AS INTEGER) END = 1
AND NOT EXISTS (SELECT 1 FROM casts c WHERE c.host = cast_threads.host AND c.state = 'blocked');

-- name: ClearCastThreads :exec
DELETE FROM cast_threads WHERE user_id = ?;

-- name: PruneCastThreads :exec
DELETE FROM cast_threads WHERE at < ? AND (mine = 0 OR state <> 'open');

-- name: AddCastOutbox :exec
INSERT INTO cast_outbox (host, note, next_at) VALUES (?, ?, ?);

-- name: CountCastOutbox :one
SELECT COUNT(*) FROM cast_outbox WHERE host = ?;

-- name: DueCastOutbox :many
SELECT * FROM cast_outbox WHERE next_at <= sqlc.arg(now) ORDER BY id LIMIT sqlc.arg(most);

-- name: DropCastOutbox :exec
DELETE FROM cast_outbox WHERE id = ?;

-- name: DelayCastOutbox :exec
UPDATE cast_outbox SET next_at = ?, tries = tries + 1 WHERE id = ?;
