-- name: CreateBot :exec
INSERT INTO users (id, username, webauthn_id, kind, owner_id, created_at) VALUES (?, ?, ?, 'bot', ?, ?);

-- name: BotsOf :many
SELECT * FROM users WHERE owner_id = ? AND state <> 'deleted' ORDER BY username;

-- name: PeopleBehind :many
-- The person who owns each of some bots. Bots of organizations have none.
SELECT b.id, o.id AS owner_id FROM users b JOIN users o ON o.id = b.owner_id
WHERE o.kind = 'person' AND b.id IN (sqlc.slice(ids));

-- name: BotsMayMerge :one
SELECT bots_merge FROM repos WHERE id = ?;

-- name: SetBotsMerge :exec
UPDATE repos SET bots_merge = ? WHERE id = ?;
