-- name: Releases :many
SELECT sqlc.embed(r), u.username, u.avatar FROM releases r JOIN users u ON u.id = r.author_id
WHERE r.repo_id = sqlc.arg(repo_id) AND (r.published_at IS NOT NULL OR CAST(sqlc.arg(drafts) AS INTEGER) = 1)
ORDER BY r.published_at IS NOT NULL, COALESCE(r.published_at, r.created_at) DESC, r.rowid DESC LIMIT sqlc.arg(most);

-- name: ReleaseByTag :one
SELECT sqlc.embed(r), u.username, u.avatar FROM releases r JOIN users u ON u.id = r.author_id WHERE r.repo_id = ? AND r.tag = ?;

-- name: ReleaseByID :one
SELECT sqlc.embed(r), u.username, u.avatar FROM releases r JOIN users u ON u.id = r.author_id WHERE r.repo_id = ? AND r.id = ?;

-- name: LatestRelease :one
SELECT * FROM releases WHERE repo_id = ? AND published_at IS NOT NULL AND early = 0 ORDER BY published_at DESC, rowid DESC LIMIT 1;

-- name: CountReleases :one
SELECT COUNT(*) FROM releases WHERE repo_id = ?;

-- name: CreateRelease :exec
INSERT INTO releases (id, repo_id, author_id, tag, target, title, notes, early, created_at, published_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateRelease :execrows
UPDATE releases SET tag = ?, target = ?, title = ?, notes = ?, early = ?, published_at = ? WHERE id = ? AND repo_id = ?;

-- name: DeleteRelease :execrows
DELETE FROM releases WHERE id = ? AND repo_id = ?;

-- name: ReleaseFiles :many
SELECT f.* FROM release_files f JOIN releases r ON r.id = f.release_id WHERE r.repo_id = ? ORDER BY f.name;

-- name: ReleaseFile :one
SELECT sqlc.embed(f), r.published_at FROM release_files f JOIN releases r ON r.id = f.release_id WHERE r.repo_id = sqlc.arg(repo_id) AND r.id = sqlc.arg(release_id) AND f.id = sqlc.arg(id);

-- name: CountReleaseFiles :one
SELECT COUNT(*) FROM release_files WHERE release_id = ?;

-- name: AddReleaseFile :exec
INSERT INTO release_files (id, release_id, name, size, sha256, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: DeleteReleaseFile :execrows
DELETE FROM release_files WHERE id = ?;

-- name: ResizeRepo :exec
UPDATE repos SET size_bytes = MAX(0, size_bytes + sqlc.arg(bytes)) WHERE id = sqlc.arg(id);
