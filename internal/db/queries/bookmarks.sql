-- name: AddBookmark :exec
INSERT INTO bookmarks (user_id, repo_id, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: RemoveBookmark :exec
DELETE FROM bookmarks WHERE user_id = ? AND repo_id = ?;

-- name: ClearBookmarks :exec
DELETE FROM bookmarks WHERE user_id = ?;

-- name: IsBookmarked :one
SELECT EXISTS (SELECT 1 FROM bookmarks WHERE user_id = ? AND repo_id = ?);

-- name: CountBookmarks :one
SELECT COUNT(*) FROM bookmarks WHERE user_id = ?;

-- name: Bookmarks :many
-- Newest first, and only what the user may see now. Keep the conditions the
-- same as in repo.Find.
SELECT sqlc.embed(r), o.username AS owner, b.created_at AS saved_at FROM bookmarks b JOIN repos r ON r.id = b.repo_id JOIN users o ON o.id = r.owner_id
WHERE b.user_id = sqlc.arg(user_id) AND r.state = 'active' AND o.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
ORDER BY b.created_at DESC, o.username, r.name LIMIT sqlc.arg(most);
