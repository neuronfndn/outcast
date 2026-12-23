-- name: CreateAdvisory :exec
INSERT INTO advisories (id, repo_id, reporter_id, state, title, details, severity, cvss, cve, products, introduced_commit, fixed_commit, credit, created_at, updated_at)
VALUES (?, ?, ?, 'open', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: AdvisoryByID :one
SELECT * FROM advisories WHERE id = ? AND repo_id = ?;

-- name: PublishedAdvisories :many
SELECT * FROM advisories WHERE repo_id = ? AND state IN ('published', 'withdrawn') ORDER BY published_at DESC, id LIMIT 200;

-- Everyone who can write sees all of them, and others the ones they reported.
-- name: PrivateAdvisories :many
SELECT * FROM advisories WHERE repo_id = sqlc.arg(repo_id) AND state IN ('open', 'closed')
AND (CAST(sqlc.arg(everything) AS INTEGER) = 1 OR reporter_id = sqlc.arg(user_id)) ORDER BY state DESC, updated_at DESC, id LIMIT 200;

-- name: CountOpenAdvisories :one
SELECT COUNT(*) FROM advisories WHERE repo_id = ? AND state = 'open';

-- name: CountOpenAdvisoriesBy :one
SELECT COUNT(*) FROM advisories WHERE repo_id = ? AND state = 'open' AND reporter_id = ?;

-- name: EditAdvisory :exec
UPDATE advisories SET title = ?, details = ?, severity = ?, cvss = ?, cve = ?, products = ?, introduced_commit = ?, fixed_commit = ?, updated_at = ? WHERE id = ?;

-- name: SetAdvisoryState :exec
UPDATE advisories SET state = ?, published_at = ?, withdrawn_at = ?, updated_at = ? WHERE id = ?;

-- name: SetAdvisoryFix :exec
UPDATE advisories SET fix_repo = ? WHERE id = ?;

-- name: SetFixedCommit :exec
UPDATE advisories SET fixed_commit = ?, updated_at = ? WHERE id = ?;

-- name: AddAdvisoryNote :exec
INSERT INTO advisory_notes (id, advisory_id, actor_id, kind, body, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: AdvisoryNotes :many
SELECT * FROM advisory_notes WHERE advisory_id = ? ORDER BY created_at, rowid LIMIT 1000;

-- name: CountAdvisoryNotes :one
SELECT COUNT(*) FROM advisory_notes WHERE advisory_id = ?;

-- name: DeleteAdvisoryNote :execrows
DELETE FROM advisory_notes WHERE id = ? AND advisory_id = ? AND kind = 'comment';

-- name: AdvisoryNote :one
SELECT * FROM advisory_notes WHERE id = ? AND advisory_id = ? AND kind = 'comment';

-- name: WritersOf :many
SELECT DISTINCT u.id, u.username FROM repo_access a JOIN users u ON u.id = a.user_id
WHERE a.repo_id = ? AND a.level >= 2 AND u.state = 'active' AND u.kind = 'person' ORDER BY u.username LIMIT 50;

-- Does not repeat a notice that is still waiting to be read.
-- name: CreateNoticeOnce :exec
INSERT INTO notices (id, user_id, body, created_at)
SELECT sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(body), sqlc.arg(created_at)
WHERE NOT EXISTS (SELECT 1 FROM notices n WHERE n.user_id = sqlc.arg(user_id) AND n.body = sqlc.arg(body));
