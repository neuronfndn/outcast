-- name: GetSettings :many
SELECT key, value FROM settings;

-- name: SetSetting :exec
INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;

-- name: InsertEvent :one
INSERT INTO events (type, repo_id, actor_id, payload, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id;

-- name: EnsureCursor :exec
INSERT INTO event_cursors (consumer, event_id) VALUES (?, 0) ON CONFLICT DO NOTHING;

-- name: FanOut :exec
INSERT INTO event_deliveries (event_id, consumer, next_at)
SELECT e.id, c.consumer, e.created_at FROM events e, event_cursors c
WHERE c.consumer = ? AND e.id > c.event_id;

-- name: AdvanceCursor :exec
UPDATE event_cursors SET event_id = COALESCE((SELECT MAX(id) FROM events), event_id) WHERE consumer = ?;

-- name: HasNewEvents :one
SELECT EXISTS (SELECT 1 FROM events WHERE id > (SELECT event_id FROM event_cursors WHERE consumer = ?));

-- name: DueDelivery :one
SELECT sqlc.embed(e), d.attempts FROM event_deliveries d JOIN events e ON e.id = d.event_id
WHERE d.consumer = ? AND d.dead = 0 AND d.next_at <= ?
ORDER BY d.event_id LIMIT 1;

-- name: FinishDelivery :exec
DELETE FROM event_deliveries WHERE consumer = ? AND event_id = ?;

-- name: FailDelivery :exec
UPDATE event_deliveries SET attempts = attempts + 1, next_at = ?, dead = ?, last_error = ?
WHERE consumer = ? AND event_id = ?;

-- name: PruneEvents :exec
DELETE FROM events WHERE created_at < sqlc.arg(before)
AND id <= COALESCE((SELECT MIN(event_id) FROM event_cursors), 0)
AND id NOT IN (SELECT event_id FROM event_deliveries WHERE dead = 0);

-- name: CountDeliveries :one
SELECT COUNT(*) AS total, CAST(COALESCE(SUM(dead), 0) AS INTEGER) AS dead FROM event_deliveries;
