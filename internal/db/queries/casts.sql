-- name: Casts :many
SELECT c.*, (SELECT COUNT(*) FROM cast_repos r WHERE r.host = c.host) AS repos FROM casts c ORDER BY c.state = 'blocked', c.host;

-- name: CastByHost :one
SELECT * FROM casts WHERE host = ?;

-- name: CastBlocked :one
-- Blocking a Cast blocks everything below its name, too.
SELECT EXISTS (SELECT 1 FROM casts WHERE state = 'blocked' AND (host = sqlc.arg(host) OR substr(sqlc.arg(host), -length(host) - 1) = '.' || host));

-- name: CountCasts :one
SELECT COUNT(*) FROM casts;

-- name: MeetCast :exec
INSERT INTO casts (host, name, state, added_at) VALUES (?, ?, 'known', ?) ON CONFLICT DO UPDATE SET name = excluded.name;

-- name: SetCast :exec
INSERT INTO casts (host, name, state, added_at) VALUES (?, ?, ?, ?)
ON CONFLICT DO UPDATE SET name = excluded.name, state = excluded.state, next_at = 0, failures = 0;

-- name: ForgetCast :execrows
DELETE FROM casts WHERE host = ?;

-- name: ForgetBelow :exec
-- What was known of a Cast that is blocked now, and of all below its name.
DELETE FROM casts WHERE state <> 'blocked' AND (host = sqlc.arg(host) OR substr(host, -length(sqlc.arg(host)) - 1) = '.' || sqlc.arg(host));

-- name: DueCasts :many
SELECT * FROM casts WHERE state <> 'blocked' AND (state = 'listed' OR sqlc.arg(listed_only) = 0) AND next_at <= sqlc.arg(now) ORDER BY next_at, host LIMIT 4;

-- name: CastIndexed :exec
UPDATE casts SET indexed_at = sqlc.arg(now), next_at = sqlc.arg(next_at), failures = 0 WHERE host = sqlc.arg(host);

-- name: CastFailed :exec
UPDATE casts SET next_at = ?, failures = failures + 1 WHERE host = ?;

-- name: ClearCastRepos :exec
DELETE FROM cast_repos WHERE host = ?;

-- name: ClearCastPeople :exec
DELETE FROM cast_people WHERE host = ?;

-- name: AddCastRepo :exec
INSERT INTO cast_repos (host, owner, name, description, created_at, pushed_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: AddCastPerson :exec
INSERT INTO cast_people (host, username, kind, bio) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: SearchCastRepos :many
-- Fits are the same as in SearchRepos.
SELECT r.host, r.owner, r.name, r.description, r.created_at, r.pushed_at,
       CAST(CASE WHEN lower(r.name) = sqlc.arg(words) OR lower(r.owner || '/' || r.name) = sqlc.arg(words) THEN 0
            WHEN instr(lower(r.name), sqlc.arg(words)) = 1 THEN 1
            WHEN instr(lower(r.owner || '/' || r.name), sqlc.arg(words)) > 0 THEN 2 ELSE 3 END AS INTEGER) AS fit,
       EXISTS (SELECT 1 FROM cast_bookmarks b WHERE b.user_id = sqlc.arg(viewer) AND b.host = r.host AND b.owner = r.owner AND b.name = r.name) AS bookmarked
FROM cast_repos r JOIN casts c ON c.host = r.host
WHERE c.state <> 'blocked' AND (c.state = 'listed' OR sqlc.arg(listed_only) = 0)
AND (instr(lower(r.owner || '/' || r.name), sqlc.arg(words)) > 0 OR instr(lower(r.description), sqlc.arg(words)) > 0)
ORDER BY fit, bookmarked DESC, COALESCE(r.pushed_at, r.created_at) DESC, r.host, r.owner, r.name LIMIT sqlc.arg(most);

-- name: SearchCastPeople :many
SELECT p.host, p.username, p.kind, p.bio,
       CAST(CASE WHEN lower(p.username) = sqlc.arg(words) THEN 0 WHEN instr(lower(p.username), sqlc.arg(words)) = 1 THEN 1 ELSE 2 END AS INTEGER) AS fit
FROM cast_people p JOIN casts c ON c.host = p.host
WHERE c.state <> 'blocked' AND (c.state = 'listed' OR sqlc.arg(listed_only) = 0) AND instr(lower(p.username), sqlc.arg(words)) > 0
ORDER BY fit, p.username, p.host LIMIT sqlc.arg(most);

-- name: DirectoryRepos :many
-- What this Cast tells others. Keep the conditions the same as in repo.Find.
SELECT sqlc.embed(r), o.username AS owner, o.kind AS owner_kind, o.bio AS owner_bio FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.state = 'active' AND r.private = 0 AND o.state = 'active'
ORDER BY COALESCE(r.pushed_at, r.created_at) DESC, r.id LIMIT ? OFFSET ?;

-- name: AddCastBookmark :exec
INSERT INTO cast_bookmarks (user_id, host, owner, name, description, created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: RemoveCastBookmark :exec
DELETE FROM cast_bookmarks WHERE user_id = ? AND host = ? AND owner = ? AND name = ?;

-- name: IsCastBookmarked :one
SELECT EXISTS (SELECT 1 FROM cast_bookmarks WHERE user_id = ? AND host = ? AND owner = ? AND name = ?);

-- name: CountCastBookmarks :one
SELECT COUNT(*) FROM cast_bookmarks WHERE user_id = ?;

-- name: CastBookmarks :many
-- Without those on Casts that cannot be opened now.
SELECT * FROM cast_bookmarks b WHERE b.user_id = sqlc.arg(user_id)
AND NOT EXISTS (SELECT 1 FROM casts c WHERE c.state = 'blocked' AND (c.host = b.host OR substr(b.host, -length(c.host) - 1) = '.' || c.host))
AND (sqlc.arg(listed_only) = 0 OR EXISTS (SELECT 1 FROM casts c WHERE c.host = b.host AND c.state = 'listed'))
ORDER BY b.created_at DESC, b.host, b.owner, b.name LIMIT sqlc.arg(most);
