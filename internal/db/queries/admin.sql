-- name: SetUserModerator :exec
UPDATE users SET is_moderator = ? WHERE id = ?;

-- name: ListStaff :many
SELECT * FROM users WHERE (is_admin = 1 OR is_moderator = 1) AND state <> 'deleted' ORDER BY is_admin DESC, username;

-- name: ListUsers :many
SELECT * FROM users
WHERE username > sqlc.arg(after) AND state <> 'deleted' AND kind = sqlc.arg(kind)
AND instr(lower(username), lower(CAST(sqlc.arg(search) AS TEXT))) > 0
AND CASE CAST(sqlc.arg(only) AS TEXT)
    WHEN 'suspended' THEN state = 'suspended'
    WHEN 'verified' THEN verified_at IS NOT NULL
    WHEN 'limits' THEN max_repos IS NOT NULL OR max_bytes IS NOT NULL
    ELSE 1 END
ORDER BY username LIMIT sqlc.arg(n);

-- name: ListAllRepos :many
SELECT sqlc.embed(r), o.username AS owner FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.state <> 'deleting' AND r.id > sqlc.arg(after)
AND instr(lower(o.username || '/' || r.name), lower(CAST(sqlc.arg(search) AS TEXT))) > 0
AND CASE CAST(sqlc.arg(only) AS TEXT)
    WHEN 'public' THEN r.private = 0
    WHEN 'private' THEN r.private = 1
    WHEN 'disabled' THEN r.state = 'disabled'
    ELSE 1 END
ORDER BY r.id LIMIT sqlc.arg(n);

-- name: LargestRepos :many
SELECT sqlc.embed(r), o.username AS owner FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.state <> 'deleting' AND instr(lower(o.username || '/' || r.name), lower(CAST(sqlc.arg(search) AS TEXT))) > 0
ORDER BY r.size_bytes DESC, r.id LIMIT sqlc.arg(n);

-- name: CastTotals :one
SELECT (SELECT COUNT(*) FROM users WHERE state <> 'deleted' AND kind = 'person') AS people,
       (SELECT COUNT(*) FROM users WHERE state <> 'deleted' AND kind = 'org') AS orgs,
       (SELECT COUNT(*) FROM users WHERE state <> 'deleted' AND kind = 'bot') AS bots,
       (SELECT COUNT(*) FROM repos WHERE state <> 'deleting') AS repos,
       (SELECT CAST(COALESCE(SUM(size_bytes), 0) AS INTEGER) FROM repos WHERE state <> 'deleting') AS bytes;

-- name: ListAudit :many
SELECT * FROM audit_log WHERE id < sqlc.arg(before)
AND (CAST(sqlc.arg(who) AS TEXT) = '' OR lower(actor_name) = lower(CAST(sqlc.arg(who) AS TEXT)) OR lower(target) = lower(CAST(sqlc.arg(who) AS TEXT)))
AND (CAST(sqlc.arg(about) AS TEXT) = '' OR substr(action, 1, instr(action, '.') - 1) = CAST(sqlc.arg(about) AS TEXT))
ORDER BY id DESC LIMIT sqlc.arg(n);

-- name: AddReport :exec
INSERT INTO reports (id, reporter_id, kind, target, repo_id, subject_id, label, url, excerpt, reason, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CountOpenReports :one
SELECT COUNT(*) FROM reports WHERE closed_at IS NULL;

-- name: CountReportsBy :one
SELECT COUNT(*) FROM reports WHERE closed_at IS NULL AND reporter_id = ?;

-- name: OpenReports :many
-- The subject is empty for people of other Casts.
SELECT sqlc.embed(r), w.username AS reporter, COALESCE(s.username, '') AS subject, COALESCE(s.state, '') AS subject_state, CAST(COALESCE(s.is_admin + s.is_moderator, 0) AS INTEGER) AS subject_staff
FROM reports r JOIN users w ON w.id = r.reporter_id LEFT JOIN users s ON s.id = r.subject_id
WHERE r.closed_at IS NULL ORDER BY r.created_at LIMIT 100;

-- name: ClosedReports :many
SELECT sqlc.embed(r), w.username AS reporter, COALESCE(s.username, '') AS subject
FROM reports r JOIN users w ON w.id = r.reporter_id LEFT JOIN users s ON s.id = r.subject_id
WHERE r.closed_at IS NOT NULL ORDER BY r.closed_at DESC LIMIT 50;

-- name: ReportByID :one
SELECT * FROM reports WHERE id = ?;

-- name: CloseReports :many
UPDATE reports SET closed_at = ?, closed_by = ?, outcome = ? WHERE kind = ? AND target = ? AND closed_at IS NULL
RETURNING reporter_id, label;

-- name: PruneReports :exec
DELETE FROM reports WHERE closed_at < ?;

-- name: HideComment :exec
INSERT INTO hidden_comments (repo_id, comment_id, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: HiddenComments :many
SELECT comment_id FROM hidden_comments WHERE repo_id = ?;

-- name: ListJobs :many
SELECT d.event_id, d.consumer, d.attempts, d.next_at, d.dead, d.last_error, e.type, e.created_at
FROM event_deliveries d JOIN events e ON e.id = d.event_id
ORDER BY d.dead DESC, d.event_id DESC LIMIT 100;

-- name: RetryJob :execrows
UPDATE event_deliveries SET dead = 0, attempts = 0, next_at = ? WHERE consumer = ? AND event_id = ? AND dead = 1;

-- name: DropJob :execrows
DELETE FROM event_deliveries WHERE consumer = ? AND event_id = ? AND dead = 1;

-- name: SaveLogo :exec
INSERT INTO logo (id, hash, type, data) VALUES (1, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET hash = excluded.hash, type = excluded.type, data = excluded.data;

-- name: DeleteLogo :exec
DELETE FROM logo;

-- name: LogoByHash :one
SELECT type, data FROM logo WHERE hash = ?;

-- name: UnhideComment :exec
DELETE FROM hidden_comments WHERE repo_id = ? AND comment_id = ?;

-- name: UndoReports :execrows
UPDATE reports SET outcome = 'undone', closed_by = ? WHERE kind = ? AND target = ? AND closed_at IS NOT NULL AND outcome = ?;
