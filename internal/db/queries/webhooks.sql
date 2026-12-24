-- name: Webhooks :many
SELECT * FROM webhooks WHERE repo_id = ? ORDER BY created_at, id;

-- name: Webhook :one
SELECT * FROM webhooks WHERE repo_id = ? AND id = ?;

-- name: AddWebhook :exec
INSERT INTO webhooks (id, repo_id, url, secret, events, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: EditWebhook :execrows
UPDATE webhooks SET url = ?, events = ? WHERE repo_id = ? AND id = ?;

-- name: SetWebhookSecret :execrows
UPDATE webhooks SET secret = ? WHERE repo_id = ? AND id = ?;

-- name: PauseWebhook :execrows
UPDATE webhooks SET paused_at = sqlc.narg(at), failures = 0, failing_since = NULL, hold_until = 0 WHERE repo_id = sqlc.arg(repo_id) AND id = sqlc.arg(id);

-- name: RemoveWebhook :execrows
DELETE FROM webhooks WHERE repo_id = ? AND id = ?;

-- name: QueueDelivery :exec
-- One that cannot keep up misses the rest.
INSERT OR IGNORE INTO webhook_deliveries (id, webhook_id, event_id, part, type, body, created_at, next_at)
SELECT sqlc.arg(id), sqlc.arg(webhook_id), sqlc.narg(event_id), sqlc.arg(part), sqlc.arg(type), sqlc.arg(body), sqlc.arg(created_at), sqlc.arg(next_at)
WHERE (SELECT COUNT(*) FROM webhook_deliveries d WHERE d.webhook_id = sqlc.arg(webhook_id) AND d.next_at IS NOT NULL) < CAST(sqlc.arg(most) AS INTEGER);

-- name: Deliveries :many
SELECT id, type, created_at, attempts, next_at, status, note, sent_at FROM webhook_deliveries WHERE webhook_id = ? ORDER BY created_at DESC, id DESC LIMIT ?;

-- name: Delivery :one
SELECT * FROM webhook_deliveries WHERE webhook_id = ? AND id = ?;

-- name: ResendDelivery :execrows
UPDATE webhook_deliveries SET next_at = ?, attempts = 0 WHERE webhook_id = ? AND id = ?;

-- name: ReleaseWebhook :exec
UPDATE webhooks SET hold_until = 0 WHERE id = ?;

-- name: DueDeliveries :many
-- One for each owner, so that nobody can fill the queue for all.
SELECT d.id, d.webhook_id, r.owner_id, CAST(MIN(d.next_at) AS INTEGER) AS due
FROM webhook_deliveries d JOIN webhooks w ON w.id = d.webhook_id JOIN repos r ON r.id = w.repo_id JOIN users o ON o.id = r.owner_id
WHERE d.next_at <= sqlc.arg(now) AND w.hold_until <= sqlc.arg(now) AND w.paused_at IS NULL AND r.state = 'active' AND o.state = 'active'
GROUP BY r.owner_id ORDER BY due LIMIT 200;

-- name: DeliveryToSend :one
SELECT d.id, d.type, d.body, d.attempts, w.id AS webhook_id, w.url, w.secret, w.failures, w.failing_since
FROM webhook_deliveries d JOIN webhooks w ON w.id = d.webhook_id WHERE d.id = ?;

-- name: HoldWebhook :exec
UPDATE webhooks SET hold_until = ? WHERE id = ?;

-- name: FinishSend :exec
UPDATE webhook_deliveries SET attempts = attempts + 1, next_at = sqlc.narg(next_at), status = sqlc.arg(status), note = sqlc.arg(note), sent_at = sqlc.arg(sent_at) WHERE id = sqlc.arg(id);

-- name: WebhookWorked :exec
UPDATE webhooks SET failures = 0, failing_since = NULL, hold_until = 0 WHERE id = ?;

-- name: WebhookFailed :exec
UPDATE webhooks SET failures = failures + 1, failing_since = COALESCE(failing_since, sqlc.arg(now)), hold_until = sqlc.arg(hold_until), paused_at = COALESCE(paused_at, sqlc.narg(paused_at)) WHERE id = sqlc.arg(id);

-- name: PruneDeliveries :exec
DELETE FROM webhook_deliveries WHERE webhook_deliveries.created_at < sqlc.arg(before) OR webhook_deliveries.id IN (
    SELECT x.id FROM (SELECT d.id, ROW_NUMBER() OVER (PARTITION BY d.webhook_id ORDER BY d.created_at DESC, d.id DESC) AS place FROM webhook_deliveries d WHERE d.next_at IS NULL) x
    WHERE x.place > CAST(sqlc.arg(keep) AS INTEGER));
