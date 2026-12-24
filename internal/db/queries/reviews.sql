-- name: ReviewRules :many
SELECT * FROM review_rules WHERE repo_id = ? ORDER BY branch;

-- name: SetReviewRule :exec
INSERT INTO review_rules (repo_id, branch, approvals, checks) VALUES (?, ?, ?, ?)
ON CONFLICT (repo_id, branch) DO UPDATE SET approvals = excluded.approvals, checks = excluded.checks;

-- name: RemoveReviewRule :execrows
DELETE FROM review_rules WHERE repo_id = ? AND branch = ?;

-- name: WritersAmong :many
-- People only: what a bot thinks of a change decides nothing.
-- The slice must stay last: sqlc numbers what follows one wrongly.
SELECT DISTINCT a.user_id FROM repo_access a JOIN users u ON u.id = a.user_id
WHERE a.repo_id = sqlc.arg(repo_id) AND a.level >= 2 AND u.state = 'active' AND u.kind = 'person' AND a.user_id IN (sqlc.slice(users));
