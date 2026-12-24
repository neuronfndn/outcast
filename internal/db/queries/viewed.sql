-- name: SetViewed :exec
INSERT INTO viewed_files (user_id, repo, number, path, mark, at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (user_id, repo, number, path) DO UPDATE SET mark = excluded.mark, at = excluded.at;

-- name: UnsetViewed :exec
DELETE FROM viewed_files WHERE user_id = ? AND repo = ? AND number = ? AND path = ?;

-- name: ViewedFiles :many
SELECT path, mark FROM viewed_files WHERE user_id = ? AND repo = ? AND number = ?;

-- name: CountViewed :one
SELECT COUNT(*) FROM viewed_files WHERE user_id = ?;

-- name: ClearViewed :exec
DELETE FROM viewed_files WHERE user_id = ?;

-- name: PruneViewed :exec
DELETE FROM viewed_files WHERE at < ?;
