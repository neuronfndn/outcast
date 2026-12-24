-- name: ClearPullPeople :exec
DELETE FROM pull_people WHERE repo_id = ? AND pull_id = ?;

-- name: AddPullPerson :exec
INSERT INTO pull_people (repo_id, pull_id, user_id, reason) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: NamedUsers :many
SELECT id, username, kind FROM users WHERE username IN (sqlc.slice(names)) AND state = 'active';

-- name: PeopleWithAccess :many
-- Everyone who was given access to a repo, with at least that level.
SELECT u.id, u.username, u.avatar FROM users u
WHERE u.kind = 'person' AND u.state = 'active' AND u.id IN (SELECT a.user_id FROM repo_access a WHERE a.repo_id = sqlc.arg(repo_id) AND a.level >= sqlc.arg(level))
ORDER BY u.username LIMIT 500;

-- The queries below show only what the user may see. Keep their conditions the
-- same as in repo.Find.

-- name: PullsFor :many
-- Open pull requests that wait for someone or name them, their own, and those of their bots.
SELECT p.repo_id, p.id, p.number, p.title, p.stack_id, p.data, r.name AS repo, r.private, r.pushed_at, o.username AS owner, CAST(MIN(w.reason) AS INTEGER) AS why
FROM (
    SELECT x.repo_id AS repo_id, x.pull_id AS pull_id, x.reason AS reason FROM pull_people x WHERE x.user_id = sqlc.arg(user_id)
    UNION ALL
    SELECT y.repo_id, y.id, 4 FROM pulls y WHERE y.author_id = sqlc.arg(user_id) AND y.state = 'open'
    UNION ALL
    SELECT z.repo_id, z.id, 4 FROM users b JOIN pulls z ON z.author_id = b.id WHERE b.owner_id = sqlc.arg(user_id) AND z.state = 'open'
) w JOIN pulls p ON p.repo_id = w.repo_id AND p.id = w.pull_id JOIN repos r ON r.id = p.repo_id JOIN users o ON o.id = r.owner_id
WHERE p.state = 'open' AND r.state = 'active' AND o.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
GROUP BY p.repo_id, p.id ORDER BY why, p.updated_at DESC, p.id LIMIT sqlc.arg(most);

-- name: ActiveRepos :many
-- Of the user and of organizations they are in, by the newest push or change to a pull request.
SELECT r.name, o.username AS owner, r.private,
       CAST(MAX(COALESCE(r.pushed_at, r.created_at), COALESCE((SELECT MAX(p.updated_at) FROM pulls p WHERE p.repo_id = r.id), 0)) AS INTEGER) AS active_at
FROM repos r JOIN users o ON o.id = r.owner_id
WHERE (r.owner_id = sqlc.arg(user_id) OR r.owner_id IN (SELECT m.org_id FROM members m WHERE m.user_id = sqlc.arg(user_id) AND m.accepted_at IS NOT NULL))
AND r.state = 'active' AND o.state = 'active'
ORDER BY active_at DESC, r.name LIMIT sqlc.arg(most);

-- What happened lately in repos the user has access to, and what people they
-- follow or vouch for did elsewhere.

-- name: OpenedLately :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, r.private, p.number, p.title, p.created_at AS at
FROM pulls p JOIN repos r ON r.id = p.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = p.author_id
WHERE ((p.repo_id IN (SELECT a.repo_id FROM repo_access a WHERE a.user_id = sqlc.arg(user_id)) AND p.updated_at >= sqlc.arg(since))
    OR (p.author_id IN (SELECT v.user_id FROM interests v WHERE v.by_id = sqlc.arg(user_id)) AND p.created_at >= sqlc.arg(since)))
AND p.created_at >= sqlc.arg(since) AND p.author_id <> sqlc.arg(user_id) AND r.state = 'active' AND o.state = 'active' AND w.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
ORDER BY p.created_at DESC LIMIT 200;

-- name: MergedLately :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, r.private, p.number, p.title, p.merged_at AS at
FROM pulls p JOIN repos r ON r.id = p.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = p.merged_by
WHERE ((p.repo_id IN (SELECT a.repo_id FROM repo_access a WHERE a.user_id = sqlc.arg(user_id)) AND p.updated_at >= sqlc.arg(since))
    OR (p.merged_by IN (SELECT v.user_id FROM interests v WHERE v.by_id = sqlc.arg(user_id)) AND p.merged_by <> '' AND p.merged_at >= sqlc.arg(since))
    OR p.author_id = sqlc.arg(user_id))
AND p.merged_at >= sqlc.arg(since) AND p.merged_by <> sqlc.arg(user_id) AND r.state = 'active' AND o.state = 'active' AND w.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
ORDER BY p.merged_at DESC LIMIT 200;

-- name: CommitsLately :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, r.private, COUNT(*) AS n, CAST(MAX(x.authored_at) AS INTEGER) AS at
FROM contributions x JOIN repos r ON r.id = x.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = x.user_id
WHERE (x.repo_id IN (SELECT a.repo_id FROM repo_access a WHERE a.user_id = sqlc.arg(user_id))
    OR x.user_id IN (SELECT v.user_id FROM interests v WHERE v.by_id = sqlc.arg(user_id)))
AND x.authored_at >= sqlc.arg(since) AND x.user_id <> sqlc.arg(user_id) AND r.state = 'active' AND o.state = 'active' AND w.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
GROUP BY x.user_id, x.repo_id, x.authored_at / 86400 ORDER BY at DESC LIMIT 200;

-- name: ReposLately :many
-- Private ones only show to people with access, like everything here.
SELECT o.username AS actor, o.avatar, o.kind, r.name AS repo, o.username AS owner, r.private, r.parent_id, r.created_at AS at
FROM repos r JOIN users o ON o.id = r.owner_id
WHERE (r.id IN (SELECT a.repo_id FROM repo_access a WHERE a.user_id = sqlc.arg(user_id))
    OR r.owner_id IN (SELECT v.user_id FROM interests v WHERE v.by_id = sqlc.arg(user_id)))
AND r.created_at >= sqlc.arg(since) AND r.owner_id <> sqlc.arg(user_id) AND r.state = 'active' AND o.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
ORDER BY r.created_at DESC LIMIT 200;

-- name: AdvisoriesLately :many
SELECT v.id, v.title, r.name AS repo, o.username AS owner, o.avatar, o.kind, r.private, CAST(v.published_at AS INTEGER) AS at
FROM advisories v JOIN repos r ON r.id = v.repo_id JOIN users o ON o.id = r.owner_id
WHERE v.state = 'published' AND v.published_at >= sqlc.arg(since) AND r.owner_id <> sqlc.arg(user_id) AND r.state = 'active' AND o.state = 'active'
AND r.id IN (SELECT a.repo_id FROM repo_access a WHERE a.user_id = sqlc.arg(user_id))
ORDER BY v.published_at DESC LIMIT 50;

-- What everyone may see, for visitors without an account.

-- name: PublicRepos :many
SELECT sqlc.embed(r), o.username AS owner FROM repos r JOIN users o ON o.id = r.owner_id
WHERE r.private = 0 AND r.state = 'active' AND r.parent_id = '' AND o.state = 'active' AND r.pushed_at IS NOT NULL
ORDER BY r.pushed_at DESC LIMIT ?;

-- name: PublicOrgs :many
SELECT username, avatar FROM public_orgs ORDER BY username LIMIT ?;

-- name: Announcements :many
SELECT sqlc.embed(n), COALESCE(u.username, '') AS author FROM announcements n LEFT JOIN users u ON u.id = n.author_id AND u.state <> 'deleted'
WHERE n.pinned = 1 OR n.created_at >= sqlc.arg(since) ORDER BY n.pinned DESC, n.created_at DESC LIMIT 100;

-- name: AddAnnouncement :exec
INSERT INTO announcements (id, author_id, body, pinned, created_at) VALUES (?, ?, ?, 0, ?);

-- name: EditAnnouncement :execrows
UPDATE announcements SET body = ?, edited_at = ? WHERE id = ?;

-- name: UnpinAnnouncements :exec
UPDATE announcements SET pinned = 0 WHERE pinned = 1;

-- name: PinAnnouncement :execrows
UPDATE announcements SET pinned = 1 WHERE id = ?;

-- name: DeleteAnnouncement :execrows
DELETE FROM announcements WHERE id = ?;

-- name: ReleasesLately :many
SELECT w.username AS actor, w.avatar, w.kind, r.name AS repo, o.username AS owner, r.private, l.tag, l.title, CAST(l.published_at AS INTEGER) AS at
FROM releases l JOIN repos r ON r.id = l.repo_id JOIN users o ON o.id = r.owner_id JOIN users w ON w.id = l.author_id
WHERE (l.repo_id IN (SELECT a.repo_id FROM repo_access a WHERE a.user_id = sqlc.arg(user_id))
    OR l.author_id IN (SELECT v.user_id FROM interests v WHERE v.by_id = sqlc.arg(user_id)))
AND l.published_at >= sqlc.arg(since) AND l.author_id <> sqlc.arg(user_id) AND r.state = 'active' AND o.state = 'active' AND w.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
ORDER BY l.published_at DESC LIMIT 50;
