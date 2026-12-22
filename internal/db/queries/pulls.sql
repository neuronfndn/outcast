-- name: SetPullsIndex :exec
UPDATE repos SET pulls_index = ? WHERE id = ?;

-- name: ReposToIndex :many
SELECT id FROM repos WHERE state = 'active' AND pulls_index <> ? LIMIT 100;

-- name: UpsertPull :exec
INSERT INTO pulls (repo_id, id, tip, number, state, title, author_id, target, source, change_id, created_at, updated_at, data)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (repo_id, id) DO UPDATE SET tip = excluded.tip, state = excluded.state, title = excluded.title,
    target = excluded.target, change_id = excluded.change_id, updated_at = excluded.updated_at, data = excluded.data;

-- name: SetPullStack :exec
UPDATE pulls SET stack_id = ? WHERE repo_id = ? AND id = ?;

-- name: UpsertStack :exec
INSERT INTO stacks (repo_id, id, tip, source, open, data) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (repo_id, id) DO UPDATE SET tip = excluded.tip, open = excluded.open, data = excluded.data;

-- name: DeletePullsOf :exec
DELETE FROM pulls WHERE repo_id = ?;

-- name: DeleteStacksOf :exec
DELETE FROM stacks WHERE repo_id = ?;

-- name: PullTips :many
SELECT id, tip FROM pulls WHERE pulls.repo_id = sqlc.arg(repo_id) UNION ALL SELECT id, tip FROM stacks WHERE stacks.repo_id = sqlc.arg(repo_id);

-- name: PullByNumber :one
SELECT * FROM pulls WHERE repo_id = ? AND number = ?;

-- name: PullByID :one
SELECT * FROM pulls WHERE repo_id = ? AND id = ?;

-- name: NextPullNumber :one
SELECT CAST(COALESCE(MAX(number), 0) + 1 AS INTEGER) FROM pulls WHERE repo_id = ?;

-- name: ListPulls :many
SELECT number, title, state, author_id, target, source, stack_id, updated_at FROM pulls
WHERE repo_id = sqlc.arg(repo_id) AND (state = 'open') = CAST(sqlc.arg(open) AS INTEGER) AND number < sqlc.arg(before)
ORDER BY number DESC LIMIT sqlc.arg(n);

-- name: OpenPullsFrom :many
SELECT * FROM pulls WHERE repo_id = ? AND source = ? AND state = 'open' AND stack_id = '';

-- name: PullsWithChange :many
SELECT id, number, state, stack_id FROM pulls WHERE repo_id = ? AND change_id = ? AND state <> 'closed';

-- name: StackByID :one
SELECT * FROM stacks WHERE repo_id = ? AND id = ?;

-- name: OpenStacksFrom :many
SELECT * FROM stacks WHERE repo_id = ? AND source = ? AND open = 1;

-- name: SetPullProblem :exec
INSERT INTO pull_problems (repo_id, object_id, message) VALUES (?, ?, ?)
ON CONFLICT (repo_id, object_id) DO UPDATE SET message = excluded.message;

-- name: ClearPullProblem :exec
DELETE FROM pull_problems WHERE repo_id = ? AND object_id = ?;

-- name: PullProblem :one
SELECT message FROM pull_problems WHERE repo_id = ? AND object_id = ?;

-- name: UserNames :many
SELECT u.id, u.username, u.verified_at,
       CAST((SELECT COUNT(*) FROM vouches v JOIN users w ON w.id = v.by_id WHERE v.user_id = u.id AND w.state = 'active') AS INTEGER) AS vouches
FROM users u WHERE u.id IN (sqlc.slice(ids)) AND u.state <> 'deleted';

-- name: OpenStacks :many
SELECT * FROM stacks WHERE repo_id = ? AND open = 1 ORDER BY rowid DESC LIMIT 100;

-- name: PullsInOpenStacks :many
SELECT p.id, p.number, p.title, p.state, p.author_id, p.updated_at FROM pulls p JOIN stacks s ON s.repo_id = p.repo_id AND s.id = p.stack_id
WHERE p.repo_id = ? AND s.open = 1;
