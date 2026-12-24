-- name: SetPullsIndex :exec
UPDATE repos SET pulls_index = ? WHERE id = ?;

-- name: ReposToIndex :many
SELECT id FROM repos WHERE state = 'active' AND pulls_index <> ? LIMIT 100;

-- name: UpsertPull :exec
INSERT INTO pulls (repo_id, id, tip, number, state, title, author_id, target, source, source_repo, change_id, created_at, updated_at, merged_by, merged_at, data)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (repo_id, id) DO UPDATE SET tip = excluded.tip, state = excluded.state, title = excluded.title,
    target = excluded.target, change_id = excluded.change_id, updated_at = excluded.updated_at,
    merged_by = excluded.merged_by, merged_at = excluded.merged_at, data = excluded.data;

-- name: SetPullStack :exec
UPDATE pulls SET stack_id = ? WHERE repo_id = ? AND id = ?;

-- name: UpsertStack :exec
INSERT INTO stacks (repo_id, id, tip, source, source_repo, open, data) VALUES (?, ?, ?, ?, ?, ?, ?)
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
SELECT number, title, state, author_id, target, source, source_repo, stack_id, updated_at,
       CAST(COALESCE(json_extract(data, '$.Revisions[#-1].Head'), '') AS TEXT) AS head FROM pulls
WHERE repo_id = sqlc.arg(repo_id) AND (state = 'open') = CAST(sqlc.arg(open) AS INTEGER) AND number < sqlc.arg(before)
ORDER BY number DESC LIMIT sqlc.arg(n);

-- name: OpenPullsFrom :many
SELECT * FROM pulls WHERE repo_id = ? AND source_repo = ? AND source = ? AND state = 'open' AND stack_id = '';

-- name: OpenPullsOnto :many
SELECT * FROM pulls WHERE repo_id = ? AND target = ? AND state = 'open' AND stack_id = '' ORDER BY number;

-- name: LastMergedFrom :one
SELECT id FROM pulls WHERE repo_id = ? AND source = ? AND source_repo = '' AND state = 'merged' AND stack_id = '' ORDER BY number DESC LIMIT 1;

-- name: PullsToFollow :many
SELECT repo_id, id, source_repo FROM pulls WHERE pulls.repo_id = sqlc.arg(repo_id) AND pulls.source_repo = '' AND pulls.source = sqlc.arg(source) AND pulls.state = 'open' AND pulls.stack_id = ''
UNION ALL
SELECT repo_id, id, source_repo FROM pulls WHERE pulls.source_repo = sqlc.arg(repo_id) AND pulls.source_repo <> '' AND pulls.source = sqlc.arg(source) AND pulls.state = 'open' AND pulls.stack_id = '';

-- name: StacksToFollow :many
SELECT repo_id, id, source_repo FROM stacks WHERE stacks.repo_id = sqlc.arg(repo_id) AND stacks.source_repo = '' AND stacks.source = sqlc.arg(source) AND stacks.open = 1
UNION ALL
SELECT repo_id, id, source_repo FROM stacks WHERE stacks.source_repo = sqlc.arg(repo_id) AND stacks.source_repo <> '' AND stacks.source = sqlc.arg(source) AND stacks.open = 1;

-- name: PullsWithChange :many
SELECT id, number, state, stack_id, source_repo FROM pulls WHERE repo_id = ? AND change_id = ? AND state <> 'closed';

-- name: StackByID :one
SELECT * FROM stacks WHERE repo_id = ? AND id = ?;

-- name: OpenStacksFrom :many
SELECT * FROM stacks WHERE repo_id = ? AND source_repo = ? AND source = ? AND open = 1;

-- name: SetPullProblem :exec
INSERT INTO pull_problems (repo_id, object_id, message) VALUES (?, ?, ?)
ON CONFLICT (repo_id, object_id) DO UPDATE SET message = excluded.message;

-- name: ClearPullProblem :exec
DELETE FROM pull_problems WHERE repo_id = ? AND object_id = ?;

-- name: PullProblem :one
SELECT message FROM pull_problems WHERE repo_id = ? AND object_id = ?;

-- name: UserNames :many
SELECT u.id, u.username, u.avatar, u.kind, u.verified_at, CAST((SELECT COUNT(*) FROM valid_vouches v WHERE v.user_id = u.id) AS INTEGER) AS vouches
FROM users u WHERE u.id IN (sqlc.slice(ids)) AND u.state <> 'deleted';

-- name: OpenStacks :many
SELECT * FROM stacks WHERE repo_id = ? AND open = 1 ORDER BY rowid DESC LIMIT 100;

-- name: PullsInOpenStacks :many
SELECT p.id, p.number, p.title, p.state, p.author_id, p.updated_at FROM pulls p JOIN stacks s ON s.repo_id = p.repo_id AND s.id = p.stack_id
WHERE p.repo_id = ? AND s.open = 1;

-- name: PullMergedAs :one
SELECT author_id, merged_by FROM pulls
WHERE repo_id = ? AND number = ? AND state = 'merged' AND CAST(json_extract(data, '$.MergedAs') AS TEXT) = CAST(sqlc.arg(oid) AS TEXT);

-- name: WroteCommit :one
-- The work in a fork is counted in the repo it came from.
SELECT x.user_id FROM contributions x JOIN repos r ON r.id = x.repo_id
WHERE x.key = sqlc.arg(key) AND (x.repo_id = sqlc.arg(repo_id) OR (x.repo_id = sqlc.arg(parent_id) AND r.private = 0 AND r.state = 'active'))
LIMIT 1;
