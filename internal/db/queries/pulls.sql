-- name: SetPullsIndex :exec
UPDATE repos SET pulls_index = ? WHERE id = ?;

-- name: ReposToIndex :many
SELECT id FROM repos WHERE state = 'active' AND pulls_index <> ? LIMIT 100;

-- name: UpsertPull :exec
INSERT INTO pulls (repo_id, id, tip, number, state, title, author_id, target, source, source_repo, change_id, created_at, updated_at, merged_by, merged_at, comments, data)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (repo_id, id) DO UPDATE SET tip = excluded.tip, state = excluded.state, title = excluded.title,
    target = excluded.target, change_id = excluded.change_id, updated_at = excluded.updated_at,
    merged_by = excluded.merged_by, merged_at = excluded.merged_at, comments = excluded.comments, data = excluded.data;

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
-- Each filter is off when it is empty. Only is a list of numbers, as JSON.
SELECT p.id, p.number, p.title, p.state, p.author_id, p.target, p.source, p.source_repo, p.stack_id, p.updated_at, p.comments,
       CAST(COALESCE(json_extract(p.data, '$.Revisions[#-1].Head'), '') AS TEXT) AS head FROM pulls p
WHERE p.repo_id = sqlc.arg(repo_id) AND (p.state = 'open') = CAST(sqlc.arg(open) AS INTEGER) AND p.number < sqlc.arg(before)
  AND (CAST(sqlc.arg(author) AS TEXT) = '' OR p.author_id = sqlc.arg(author) OR p.author_id IN (SELECT b.id FROM users b WHERE b.owner_id = sqlc.arg(author)))
  AND (CAST(sqlc.arg(words) AS TEXT) = '' OR instr(lower(p.title), lower(sqlc.arg(words))) > 0)
  AND (CAST(sqlc.arg(only) AS TEXT) = '' OR p.number IN (SELECT value FROM json_each(iif(sqlc.arg(only) = '', '[]', sqlc.arg(only)))))
ORDER BY p.number DESC LIMIT sqlc.arg(n);

-- name: CountPulls :one
SELECT COUNT(*) AS open, COUNT(CASE WHEN p.author_id = sqlc.arg(viewer) OR p.author_id IN (SELECT b.id FROM users b WHERE b.owner_id = sqlc.arg(viewer)) THEN 1 END) AS mine
FROM pulls p WHERE p.repo_id = sqlc.arg(repo_id) AND p.state = 'open';

-- name: PullsAskedOf :many
-- Open push requests that wait for a review of this person.
SELECT p.number FROM pull_people x JOIN pulls p ON p.repo_id = x.repo_id AND p.id = x.pull_id
WHERE x.repo_id = ? AND x.user_id = ? AND x.reason = 1;

-- name: OpenVerdicts :many
-- Only those that count when merging: of people who can write.
SELECT p.id, p.number, p.target, v.verdict, COUNT(*) AS n FROM pull_verdicts v JOIN pulls p ON p.repo_id = v.repo_id AND p.id = v.pull_id
JOIN users u ON u.id = v.user_id
WHERE v.repo_id = ? AND u.state = 'active' AND u.kind = 'person'
  AND EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = v.repo_id AND a.user_id = v.user_id AND a.level >= 2)
GROUP BY p.id, p.number, p.target, v.verdict;

-- name: ClearVerdicts :exec
DELETE FROM pull_verdicts WHERE repo_id = ? AND pull_id = ?;

-- name: AddVerdict :exec
INSERT INTO pull_verdicts (repo_id, pull_id, user_id, verdict) VALUES (?, ?, ?, ?);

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
