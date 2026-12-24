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
       CAST(EXISTS (SELECT 1 FROM cast_bookmarks b WHERE b.user_id = sqlc.arg(viewer) AND b.host = r.host AND b.owner = r.owner AND b.name = r.name)
        OR EXISTS (SELECT 1 FROM cast_vouches v WHERE v.user_id = sqlc.arg(viewer) AND v.host = r.host AND v.username = r.owner AND v.valid = 1)
        OR EXISTS (SELECT 1 FROM cast_follows f WHERE f.user_id = sqlc.arg(viewer) AND f.host = r.host AND f.owner = r.owner AND f.name IN ('', r.name)) AS BOOLEAN) AS close
FROM cast_repos r JOIN casts c ON c.host = r.host
WHERE c.state <> 'blocked' AND (c.state = 'listed' OR sqlc.arg(listed_only) = 0)
AND (instr(lower(r.owner || '/' || r.name), sqlc.arg(words)) > 0 OR instr(lower(r.description), sqlc.arg(words)) > 0)
ORDER BY fit, close DESC, COALESCE(r.pushed_at, r.created_at) DESC, r.host, r.owner, r.name LIMIT sqlc.arg(most);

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

-- name: ClearCastBookmarks :exec
DELETE FROM cast_bookmarks WHERE user_id = ?;

-- name: AddCastFollow :exec
INSERT INTO cast_follows (user_id, host, owner, name, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: RemoveCastFollow :exec
DELETE FROM cast_follows WHERE user_id = ? AND host = ? AND owner = ? AND name = ?;

-- name: ClearCastFollows :exec
DELETE FROM cast_follows WHERE user_id = ?;

-- name: IsCastFollowed :one
SELECT EXISTS (SELECT 1 FROM cast_follows WHERE user_id = ? AND host = ? AND owner = ? AND name = ?);

-- name: CountCastFollows :one
SELECT COUNT(*) FROM cast_follows WHERE user_id = ?;

-- name: CastFollows :many
-- Also those on Casts that cannot be opened now, so that they can be removed.
SELECT * FROM cast_follows WHERE user_id = ? ORDER BY created_at DESC, host, owner, name;

-- name: SetCastVouch :exec
INSERT INTO cast_vouches (user_id, host, username, valid, changed_at, next_at) VALUES (sqlc.arg(user_id), sqlc.arg(host), sqlc.arg(username), sqlc.arg(valid), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT DO UPDATE SET valid = excluded.valid, changed_at = MAX(excluded.changed_at, changed_at + 1), next_at = excluded.next_at, tries = 0, refused = 0
WHERE valid <> excluded.valid;

-- name: RetractCastVouches :exec
UPDATE cast_vouches SET valid = 0, changed_at = MAX(changed_at + 1, sqlc.arg(now)), next_at = sqlc.arg(now), tries = 0 WHERE user_id = sqlc.arg(user_id) AND valid = 1;

-- name: CountCastVouches :one
SELECT COUNT(*) FROM cast_vouches WHERE user_id = ?;

-- name: CastVouch :one
SELECT * FROM cast_vouches WHERE user_id = ? AND host = ? AND username = ? AND valid = 1;

-- name: CastVouchers :many
-- People here who vouch for someone there, like Vouchers.
SELECT w.id, w.username, w.avatar, w.verified_at, v.changed_at AS created_at, CAST((SELECT COUNT(*) FROM valid_vouches x WHERE x.user_id = w.id) AS INTEGER) AS vouches
FROM cast_vouches v JOIN users w ON w.id = v.user_id
WHERE v.host = ? AND v.username = ? AND v.valid = 1 AND w.state = 'active' ORDER BY v.changed_at DESC, w.username;

-- name: DueCastVouches :many
SELECT v.*, u.username AS by_name FROM cast_vouches v JOIN users u ON u.id = v.user_id WHERE v.next_at <= sqlc.arg(now) ORDER BY v.next_at LIMIT sqlc.arg(most);

-- name: CastVouchSent :exec
-- Only if nothing changed while it was on its way.
UPDATE cast_vouches SET next_at = sqlc.arg(next_at), tries = tries + 1, refused = sqlc.arg(refused)
WHERE user_id = sqlc.arg(user_id) AND host = sqlc.arg(host) AND username = sqlc.arg(username) AND changed_at = sqlc.arg(changed_at);

-- name: PruneCastVouches :exec
DELETE FROM cast_vouches WHERE valid = 0 AND next_at IS NULL;

-- name: GuestTarget :one
-- Someone whom other Casts can know about, as they have a public repo.
SELECT u.id FROM users u WHERE u.username = ? AND u.state = 'active' AND u.kind <> 'bot'
AND EXISTS (SELECT 1 FROM repos r WHERE r.owner_id = u.id AND r.private = 0 AND r.state = 'active');

-- name: SetGuestVouch :exec
INSERT INTO guest_vouches (user_id, host, by_name, valid, changed_at, arrived_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT DO UPDATE SET valid = excluded.valid, changed_at = excluded.changed_at, arrived_at = excluded.arrived_at WHERE excluded.changed_at > changed_at;

-- name: CountGuestVouches :one
-- Not counting the one by by_name.
SELECT COUNT(*) AS everywhere, CAST(COALESCE(SUM(host = sqlc.arg(host)), 0) AS INTEGER) AS there FROM guest_vouches
WHERE user_id = sqlc.arg(user_id) AND NOT (host = sqlc.arg(host) AND by_name = sqlc.arg(by_name));

-- name: EndGuestVouch :exec
UPDATE guest_vouches SET valid = 0, changed_at = sqlc.arg(changed_at), arrived_at = sqlc.arg(arrived_at)
WHERE user_id = sqlc.arg(user_id) AND host = sqlc.arg(host) AND by_name = sqlc.arg(by_name) AND changed_at < sqlc.arg(changed_at);

-- name: GuestVouches :many
-- Whom the viewer vouches for comes first. Hidden ones only show to whom they are about.
SELECT g.host, g.by_name, g.changed_at, g.hidden,
       EXISTS (SELECT 1 FROM cast_vouches v WHERE v.user_id = sqlc.arg(viewer) AND v.host = g.host AND v.username = g.by_name AND v.valid = 1) AS close
FROM guest_vouches g WHERE g.user_id = sqlc.arg(user_id) AND g.valid = 1 AND (g.hidden = 0 OR sqlc.arg(mine) = 1)
AND NOT EXISTS (SELECT 1 FROM casts c WHERE c.state = 'blocked' AND (c.host = g.host OR substr(g.host, -length(c.host) - 1) = '.' || c.host))
AND (sqlc.arg(listed_only) = 0 OR EXISTS (SELECT 1 FROM casts c WHERE c.host = g.host AND c.state = 'listed'))
ORDER BY close DESC, g.changed_at DESC, g.host, g.by_name LIMIT sqlc.arg(most);

-- name: HideGuestVouch :execrows
UPDATE guest_vouches SET hidden = ? WHERE user_id = ? AND host = ? AND by_name = ?;

-- name: ClearGuestVouches :exec
DELETE FROM guest_vouches WHERE user_id = ?;

-- name: PruneGuestVouches :exec
DELETE FROM guest_vouches WHERE valid = 0 AND hidden = 0 AND arrived_at < ?;

-- name: PeerKey :one
SELECT key FROM cast_peers WHERE host = ?;

-- name: CountPeers :one
SELECT COUNT(*) FROM cast_peers;

-- name: PrunePeers :exec
-- Those that nobody here has to do with any more.
DELETE FROM cast_peers WHERE host NOT IN (SELECT g.host FROM guest_vouches g UNION SELECT f.host FROM cast_follows f UNION SELECT v.host FROM cast_vouches v);

-- name: SetPeerKey :exec
INSERT INTO cast_peers (host, key) VALUES (?, ?) ON CONFLICT DO UPDATE SET key = excluded.key;

-- name: OfferPeerKey :exec
UPDATE cast_peers SET new_key = ? WHERE host = ?;

-- name: AcceptPeerKey :execrows
UPDATE cast_peers SET key = new_key, new_key = NULL WHERE host = ? AND new_key IS NOT NULL;

-- name: PeersWithNewKey :many
SELECT host FROM cast_peers WHERE new_key IS NOT NULL ORDER BY host LIMIT 100;

-- name: HostsWithNews :many
-- Casts with someone or something that people here are interested in.
SELECT x.host FROM (SELECT f.host AS host FROM cast_follows f UNION SELECT v.host FROM cast_vouches v WHERE v.valid = 1) x
LEFT JOIN cast_peers p ON p.host = x.host WHERE COALESCE(p.news_at, 0) <= sqlc.arg(now) ORDER BY COALESCE(p.news_at, 0), x.host LIMIT sqlc.arg(most);

-- name: NewsWanted :many
SELECT f.owner AS owner, f.name AS name FROM cast_follows f WHERE f.host = sqlc.arg(host)
UNION SELECT v.username, '' FROM cast_vouches v WHERE v.host = sqlc.arg(host) AND v.valid = 1 ORDER BY 1, 2 LIMIT 1000;

-- name: SetNewsAt :exec
INSERT INTO cast_peers (host, news_at) VALUES (?, ?) ON CONFLICT DO UPDATE SET news_at = excluded.news_at;

-- name: ClearCastNews :exec
DELETE FROM cast_news WHERE host = ?;

-- name: PruneCastNews :exec
DELETE FROM cast_news WHERE at < ?;

-- name: AddCastNews :exec
INSERT INTO cast_news (host, kind, actor, avatar, type, repo, number, title, tag, n, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CastNews :many
SELECT * FROM cast_news n WHERE n.at >= sqlc.arg(since)
AND (EXISTS (SELECT 1 FROM cast_follows f WHERE f.user_id = sqlc.arg(user_id) AND f.host = n.host AND (f.name = '' AND f.owner = n.actor OR f.name <> '' AND f.owner || '/' || f.name = n.repo))
  OR EXISTS (SELECT 1 FROM cast_vouches v WHERE v.user_id = sqlc.arg(user_id) AND v.host = n.host AND v.username = n.actor AND v.valid = 1))
AND NOT EXISTS (SELECT 1 FROM casts c WHERE c.state = 'blocked' AND (c.host = n.host OR substr(n.host, -length(c.host) - 1) = '.' || c.host))
AND (sqlc.arg(listed_only) = 0 OR EXISTS (SELECT 1 FROM casts c WHERE c.host = n.host AND c.state = 'listed'))
ORDER BY n.at DESC LIMIT 200;

-- What this Cast tells others about the public work of people and in repos.
-- People without a public repo are left out, as nobody outside may know them.
-- The time has to come before the lists, or sqlc numbers the parameters wrongly.

-- name: NewsPeople :many
SELECT u.id FROM users u WHERE u.username IN (sqlc.slice(names)) AND u.state = 'active'
AND EXISTS (SELECT 1 FROM repos r WHERE r.owner_id = u.id AND r.private = 0 AND r.state = 'active');

-- name: NewsRepo :one
SELECT r.id FROM repos r JOIN users o ON o.id = r.owner_id WHERE o.username = ? AND r.name = ? AND r.private = 0 AND r.state = 'active' AND o.state = 'active';

-- name: NewsOpened :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, p.number, p.title, p.created_at AS at
FROM pulls p JOIN repos r ON r.id = p.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = p.author_id
WHERE p.created_at >= sqlc.arg(since) AND (p.author_id IN (sqlc.slice(people)) OR p.repo_id IN (sqlc.slice(repos)))
AND r.private = 0 AND r.state = 'active' AND o.state = 'active' AND w.state = 'active' ORDER BY p.created_at DESC LIMIT 200;

-- name: NewsMerged :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, p.number, p.title, CAST(p.merged_at AS INTEGER) AS at
FROM pulls p JOIN repos r ON r.id = p.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = p.merged_by
WHERE p.merged_at >= sqlc.arg(since) AND (p.merged_by IN (sqlc.slice(people)) OR p.repo_id IN (sqlc.slice(repos)))
AND r.private = 0 AND r.state = 'active' AND o.state = 'active' AND w.state = 'active' ORDER BY p.merged_at DESC LIMIT 200;

-- name: NewsCommits :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, COUNT(*) AS n, CAST(MAX(x.authored_at) AS INTEGER) AS at
FROM contributions x JOIN repos r ON r.id = x.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = x.user_id
WHERE x.authored_at >= sqlc.arg(since) AND (x.user_id IN (sqlc.slice(people)) OR x.repo_id IN (sqlc.slice(repos)))
AND r.private = 0 AND r.state = 'active' AND o.state = 'active' AND w.state = 'active'
AND EXISTS (SELECT 1 FROM repos y WHERE y.owner_id = w.id AND y.private = 0 AND y.state = 'active')
GROUP BY x.user_id, x.repo_id, x.authored_at / 86400 ORDER BY at DESC LIMIT 200;

-- name: NewsRepos :many
SELECT o.username AS actor, o.avatar, o.kind, r.name AS repo, r.parent_id, r.created_at AS at FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.created_at >= sqlc.arg(since) AND r.owner_id IN (sqlc.slice(people)) AND r.private = 0 AND r.state = 'active' AND o.state = 'active' ORDER BY r.created_at DESC LIMIT 200;

-- name: NewsReleases :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, l.tag, l.title, CAST(l.published_at AS INTEGER) AS at
FROM releases l JOIN repos r ON r.id = l.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = l.author_id
WHERE l.published_at >= sqlc.arg(since) AND (l.author_id IN (sqlc.slice(people)) OR l.repo_id IN (sqlc.slice(repos)))
AND r.private = 0 AND r.state = 'active' AND o.state = 'active' AND w.state = 'active' ORDER BY l.published_at DESC LIMIT 200;
