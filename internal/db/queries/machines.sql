-- name: CreateMachine :exec
INSERT INTO machines (id, user_id, name, client, scope, refresh_hash, renewed_at, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListMachines :many
SELECT * FROM machines WHERE user_id = ? AND expires_at > sqlc.arg(now) ORDER BY COALESCE(last_used_at, created_at) DESC, id;

-- name: CountMachines :one
SELECT COUNT(*) FROM machines WHERE user_id = ? AND expires_at > sqlc.arg(now);

-- name: MachineByRefresh :one
SELECT sqlc.embed(m), sqlc.embed(u) FROM machines m JOIN users u ON u.id = m.user_id
WHERE (m.refresh_hash = sqlc.arg(hash) OR m.previous_hash = sqlc.arg(hash)) AND m.expires_at > sqlc.arg(now);

-- name: RenewMachine :exec
UPDATE machines SET previous_hash = sqlc.arg(previous), refresh_hash = sqlc.arg(refresh), renewed_at = sqlc.arg(now), in_use = 0, expires_at = sqlc.arg(expires_at) WHERE id = sqlc.arg(id);

-- name: TouchMachine :exec
UPDATE machines SET last_used_at = ?, in_use = 1 WHERE id = ?;

-- name: DeleteMachine :execrows
DELETE FROM machines WHERE id = ? AND user_id = ?;

-- name: DeleteUserMachines :exec
DELETE FROM machines WHERE user_id = ?;

-- name: PruneMachines :exec
DELETE FROM machines WHERE expires_at < ?;

-- name: CreateMachineToken :exec
INSERT INTO machine_tokens (hash, machine_id, expires_at) VALUES (?, ?, ?);

-- name: MachineByToken :one
SELECT sqlc.embed(m), sqlc.embed(u) FROM machine_tokens t JOIN machines m ON m.id = t.machine_id JOIN users u ON u.id = m.user_id
WHERE t.hash = ? AND t.expires_at > sqlc.arg(now) AND m.expires_at > sqlc.arg(now) AND u.state = 'active' AND u.kind = 'person';

-- name: PruneMachineTokens :exec
DELETE FROM machine_tokens WHERE expires_at < ?;

-- name: CreateMachineLogin :exec
INSERT INTO machine_logins (hash, user_code, client, name, scope, address, redirect_uri, challenge, state, user_id, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CountMachineLogins :one
SELECT COUNT(*) FROM machine_logins WHERE state = 'waiting';

-- name: MachineLogin :one
SELECT * FROM machine_logins WHERE hash = ?;

-- name: MachineLoginByCode :one
SELECT * FROM machine_logins WHERE user_code = ? AND state = 'waiting' AND expires_at > sqlc.arg(now);

-- name: AnswerMachineLogin :execrows
UPDATE machine_logins SET state = ?, user_id = ? WHERE hash = ? AND state = 'waiting';

-- name: UseMachineLogin :execrows
UPDATE machine_logins SET state = 'used', machine_id = ? WHERE hash = ? AND state = 'allowed';

-- name: DeleteUserMachineLogins :exec
DELETE FROM machine_logins WHERE user_id = ?;

-- name: PruneMachineLogins :exec
DELETE FROM machine_logins WHERE expires_at < ?;
