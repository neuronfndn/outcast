-- The conditions on access are the same as in repo.Find. They count twice:
-- when something arrives and when it is read.

-- name: Reachable :many
-- Of these users, the people who may hear about a repo. For a bot it is
-- whoever owns it.
SELECT u.id AS via, p.id, p.username FROM users u JOIN users p ON p.id = CASE WHEN u.kind = 'bot' THEN u.owner_id ELSE u.id END
JOIN repos r ON r.id = sqlc.arg(repo_id) JOIN users o ON o.id = r.owner_id
WHERE p.kind = 'person' AND p.state = 'active' AND r.state = 'active' AND o.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = p.id))
AND u.id IN (sqlc.slice(ids));

-- name: Watchers :many
SELECT p.id FROM users p JOIN repos r ON r.id = sqlc.arg(repo_id)
WHERE p.kind = 'person' AND p.id IN (
    SELECT w.user_id FROM watches w WHERE w.repo_id = sqlc.arg(repo_id) AND w.watched = 1
    UNION SELECT a.user_id FROM repo_access a WHERE a.repo_id = sqlc.arg(repo_id) AND a.level >= 3)
AND NOT EXISTS (SELECT 1 FROM watches n WHERE n.repo_id = r.id AND n.user_id = p.id AND n.watched = 0);

-- name: MutedBy :many
SELECT user_id FROM mutes WHERE repo_id = ? AND kind = ? AND item = ?;

-- name: InboxItem :one
SELECT * FROM inbox WHERE user_id = ? AND repo_id = ? AND kind = ? AND item = ?;

-- name: PutInbox :exec
INSERT INTO inbox (user_id, repo_id, kind, item, why, what, actor_id, event_id, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (user_id, repo_id, kind, item) DO UPDATE SET why = excluded.why, what = excluded.what, actor_id = excluded.actor_id, event_id = excluded.event_id, at = excluded.at, read_at = NULL;

-- name: Inbox :many
SELECT i.repo_id, i.kind, i.item, i.why, i.what, i.actor_id, i.at, i.read_at IS NULL AS unread, r.name AS repo, o.username AS owner, r.private,
       COALESCE(w.username, '') AS actor, COALESCE(w.avatar, '') AS avatar,
       CAST(COALESCE(p.title, x.tag, v.title) AS TEXT) AS title, COALESCE(p.state, '') AS state
FROM inbox i JOIN repos r ON r.id = i.repo_id JOIN users o ON o.id = r.owner_id LEFT JOIN users w ON w.id = i.actor_id AND w.state <> 'deleted'
LEFT JOIN pulls p ON i.kind = 'pull' AND p.repo_id = i.repo_id AND p.number = CAST(i.item AS INTEGER)
LEFT JOIN releases x ON i.kind = 'release' AND x.id = i.item AND x.published_at IS NOT NULL
LEFT JOIN advisories v ON i.kind = 'alert' AND v.id = i.item AND v.state = 'published' AND EXISTS (SELECT 1 FROM repos s WHERE s.id = v.repo_id AND s.private = 0 AND s.state = 'active')
WHERE i.user_id = sqlc.arg(user_id) AND (i.read_at IS NULL OR CAST(sqlc.arg(everything) AS INTEGER) = 1)
AND COALESCE(p.title, x.tag, v.title) IS NOT NULL AND r.state = 'active' AND o.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)))
ORDER BY i.at DESC, i.repo_id, i.item LIMIT sqlc.arg(most);

-- name: CountUnread :one
SELECT COUNT(*) FROM inbox i JOIN repos r ON r.id = i.repo_id
WHERE i.user_id = sqlc.arg(user_id) AND i.read_at IS NULL AND r.state = 'active'
AND (r.private = 0 OR EXISTS (SELECT 1 FROM repo_access a WHERE a.repo_id = r.id AND a.user_id = sqlc.arg(user_id)));

-- name: ReadInbox :exec
UPDATE inbox SET read_at = ? WHERE user_id = ? AND repo_id = ? AND kind = ? AND item = ? AND read_at IS NULL;

-- name: ReadAllInbox :exec
UPDATE inbox SET read_at = sqlc.arg(now) WHERE user_id = sqlc.arg(user_id) AND read_at IS NULL AND at <= sqlc.arg(until);

-- name: PruneInbox :exec
DELETE FROM inbox WHERE read_at < sqlc.arg(read_before) OR at < sqlc.arg(before);

-- name: SetWatch :exec
INSERT INTO watches (user_id, repo_id, watched) VALUES (?, ?, ?) ON CONFLICT (user_id, repo_id) DO UPDATE SET watched = excluded.watched;

-- name: Watch :one
SELECT watched FROM watches WHERE user_id = ? AND repo_id = ?;

-- name: Mute :exec
INSERT INTO mutes (user_id, repo_id, kind, item) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: Unmute :exec
DELETE FROM mutes WHERE user_id = ? AND repo_id = ? AND kind = ? AND item = ?;

-- name: IsMuted :one
SELECT EXISTS (SELECT 1 FROM mutes WHERE user_id = ? AND repo_id = ? AND kind = ? AND item = ?);

-- name: WantInboxMail :exec
INSERT INTO inbox_mail (user_id) VALUES (?) ON CONFLICT DO NOTHING;

-- name: NoInboxMail :exec
DELETE FROM inbox_mail WHERE user_id = ?;

-- name: WantsInboxMail :one
SELECT EXISTS (SELECT 1 FROM inbox_mail WHERE user_id = ?);

-- name: InboxAddress :one
SELECT e.address FROM inbox_mail m JOIN emails e ON e.user_id = m.user_id
WHERE m.user_id = ? AND e.verified_at IS NOT NULL ORDER BY e.verified_at, e.id LIMIT 1;

-- name: ClearInbox :exec
DELETE FROM inbox WHERE user_id = ?;

-- name: ClearWatches :exec
DELETE FROM watches WHERE user_id = ?;

-- name: ClearMutes :exec
DELETE FROM mutes WHERE user_id = ?;
