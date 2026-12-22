-- name: SetProfile :exec
UPDATE users SET pronouns = ?, bio = ?, location = ?, links = ?, show_private = ? WHERE id = ?;

-- name: SetUserAvatar :exec
UPDATE users SET avatar = ? WHERE id = ?;

-- name: SaveAvatar :exec
INSERT INTO avatars (user_id, hash, type, data) VALUES (?, ?, ?, ?)
ON CONFLICT (user_id) DO UPDATE SET hash = excluded.hash, type = excluded.type, data = excluded.data;

-- name: DeleteAvatar :exec
DELETE FROM avatars WHERE user_id = ?;

-- name: AvatarByHash :one
SELECT type, data FROM avatars WHERE hash = ?;

-- The queries below that take a viewer show only what the viewer may see. Keep their
-- conditions the same as in repo.Find.

-- name: ProfileRepos :many
SELECT * FROM repos r
WHERE r.owner_id = sqlc.arg(owner_id) AND (r.state = 'active' OR (r.state = 'disabled' AND r.owner_id = sqlc.arg(viewer)))
AND (r.private = 0 OR r.owner_id = sqlc.arg(viewer) OR EXISTS (SELECT 1 FROM collaborators c WHERE c.repo_id = r.id AND c.user_id = sqlc.arg(viewer)))
ORDER BY COALESCE(r.pushed_at, r.created_at) DESC, r.name;

-- name: CommitsByMonth :many
SELECT CAST(strftime('%Y%m', x.authored_at, 'unixepoch') AS INTEGER) AS month, COUNT(*) AS n
FROM contributions x JOIN repos r ON r.id = x.repo_id
WHERE x.user_id = sqlc.arg(user_id) AND x.authored_at >= sqlc.arg(since) AND r.state = 'active' AND EXISTS (SELECT 1 FROM users u WHERE u.id = r.owner_id AND u.state = 'active')
AND (r.private = 0 OR r.owner_id = sqlc.arg(viewer) OR EXISTS (SELECT 1 FROM collaborators c WHERE c.repo_id = r.id AND c.user_id = sqlc.arg(viewer)))
GROUP BY month;

-- name: PullsByMonth :many
SELECT CAST(strftime('%Y%m', p.created_at, 'unixepoch') AS INTEGER) AS month, COUNT(*) AS n
FROM pulls p JOIN repos r ON r.id = p.repo_id
WHERE p.author_id = sqlc.arg(user_id) AND p.created_at >= sqlc.arg(since) AND r.state = 'active' AND EXISTS (SELECT 1 FROM users u WHERE u.id = r.owner_id AND u.state = 'active')
AND (r.private = 0 OR r.owner_id = sqlc.arg(viewer) OR EXISTS (SELECT 1 FROM collaborators c WHERE c.repo_id = r.id AND c.user_id = sqlc.arg(viewer)))
GROUP BY month;

-- HiddenByMonth counts exactly what the queries above leave out because the
-- repo is private. It must never tell repos or kinds of work apart.

-- name: HiddenByMonth :many
SELECT CAST(strftime('%Y%m', w.at, 'unixepoch') AS INTEGER) AS month, COUNT(*) AS n
FROM (
    SELECT x.repo_id AS repo_id, x.authored_at AS at FROM contributions x WHERE x.user_id = sqlc.arg(user_id) AND x.authored_at >= sqlc.arg(since)
    UNION ALL
    SELECT p.repo_id, p.created_at FROM pulls p WHERE p.author_id = sqlc.arg(user_id) AND p.created_at >= sqlc.arg(since)
    UNION ALL
    SELECT o.id, o.created_at FROM repos o WHERE o.owner_id = sqlc.arg(user_id) AND o.created_at >= sqlc.arg(since)
) w JOIN repos r ON r.id = w.repo_id
WHERE r.state = 'active' AND r.private = 1 AND r.owner_id <> sqlc.arg(viewer) AND EXISTS (SELECT 1 FROM users u WHERE u.id = r.owner_id AND u.state = 'active')
AND NOT EXISTS (SELECT 1 FROM collaborators c WHERE c.repo_id = r.id AND c.user_id = sqlc.arg(viewer))
GROUP BY month;

-- name: AddContribution :exec
INSERT INTO contributions (repo_id, key, user_id, authored_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: SetRepoLanguage :exec
UPDATE repos SET language = ? WHERE id = ?;

-- name: SetRepoDescription :exec
UPDATE repos SET description = ? WHERE id = ?;

-- name: Showcase :many
SELECT * FROM showcase WHERE user_id = ? ORDER BY position, id;

-- name: AddShowcase :exec
INSERT INTO showcase (id, user_id, position, kind, repo_id, pull_id, title, about, url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: MoveShowcase :exec
UPDATE showcase SET position = ? WHERE id = ? AND user_id = ?;

-- name: RemoveShowcase :execrows
DELETE FROM showcase WHERE id = ? AND user_id = ?;

-- name: ClearShowcase :exec
DELETE FROM showcase WHERE user_id = ?;

-- name: MergedPulls :many
-- What someone got merged, in repos the viewer may see. Newest first.
SELECT p.repo_id, p.id, p.number, p.title, r.name AS repo, r.private, o.username AS owner
FROM pulls p JOIN repos r ON r.id = p.repo_id JOIN users o ON o.id = r.owner_id
WHERE p.author_id = sqlc.arg(author_id) AND p.state = 'merged' AND r.state = 'active' AND o.state = 'active'
AND (r.private = 0 OR r.owner_id = sqlc.arg(viewer) OR EXISTS (SELECT 1 FROM collaborators c WHERE c.repo_id = r.id AND c.user_id = sqlc.arg(viewer)))
ORDER BY p.updated_at DESC, p.id LIMIT sqlc.arg(most);

-- name: MergedPull :one
SELECT p.repo_id, p.id, p.number, p.title, r.name AS repo, r.private, o.username AS owner
FROM pulls p JOIN repos r ON r.id = p.repo_id JOIN users o ON o.id = r.owner_id
WHERE p.repo_id = sqlc.arg(repo_id) AND p.id = sqlc.arg(id) AND p.author_id = sqlc.arg(author_id) AND p.state = 'merged' AND r.state = 'active' AND o.state = 'active'
AND (r.private = 0 OR r.owner_id = sqlc.arg(viewer) OR EXISTS (SELECT 1 FROM collaborators c WHERE c.repo_id = r.id AND c.user_id = sqlc.arg(viewer)));

-- Only people with an active account count.

-- name: Vouchers :many
SELECT w.username FROM vouches v JOIN users w ON w.id = v.by_id
WHERE v.user_id = ? AND w.state = 'active' ORDER BY v.created_at DESC, w.username;

-- name: Vouch :exec
INSERT INTO vouches (user_id, by_id, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: Unvouch :exec
DELETE FROM vouches WHERE user_id = ? AND by_id = ?;

-- name: ClearVouches :exec
DELETE FROM vouches WHERE user_id = sqlc.arg(id) OR by_id = sqlc.arg(id);

-- name: SetUserVerified :exec
UPDATE users SET verified_at = ? WHERE id = ?;
