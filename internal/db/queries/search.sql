-- Both show only what the viewer may see. Keep the conditions the same as in
-- repo.Find. The words are in lower case and compared as they are, so no
-- character in them has a special meaning.

-- name: SearchRepos :many
SELECT sqlc.embed(r), o.username AS owner,
       CAST(CASE WHEN lower(r.name) = sqlc.arg(words) OR lower(o.username || '/' || r.name) = sqlc.arg(words) THEN 0
            WHEN instr(lower(r.name), sqlc.arg(words)) = 1 THEN 1
            WHEN instr(lower(o.username || '/' || r.name), sqlc.arg(words)) > 0 THEN 2 ELSE 3 END AS INTEGER) AS fit,
       CAST(EXISTS (SELECT 1 FROM bookmarks b WHERE b.repo_id = r.id AND b.user_id = sqlc.arg(viewer))
            OR EXISTS (SELECT 1 FROM vouches v WHERE v.user_id = r.owner_id AND v.by_id = sqlc.arg(viewer)) AS BOOLEAN) AS close
FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.state = 'active' AND o.state = 'active'
AND (instr(lower(o.username || '/' || r.name), sqlc.arg(words)) > 0 OR instr(lower(r.description), sqlc.arg(words)) > 0)
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(viewer)))
ORDER BY fit, COALESCE(r.pushed_at, r.created_at) DESC, o.username, r.name LIMIT sqlc.arg(most);

-- name: SearchPeople :many
-- The fit is a column because sqlc does not see arguments after ORDER BY.
SELECT u.id, u.username, u.avatar, u.kind, u.bio,
       CAST(CASE WHEN lower(u.username) = sqlc.arg(words) THEN 0 WHEN instr(lower(u.username), sqlc.arg(words)) = 1 THEN 1 ELSE 2 END AS INTEGER) AS fit
FROM users u WHERE u.state = 'active' AND instr(lower(u.username), sqlc.arg(words)) > 0
ORDER BY fit, u.username LIMIT sqlc.arg(most);
