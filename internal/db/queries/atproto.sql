-- name: AddAtprotoAccount :exec
INSERT INTO atproto_accounts (identity_id, user_id, handle, checked_at, name, picture, picture_type, picture_data) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: AtprotoAccount :one
SELECT a.identity_id, a.handle, a.checked_at, a.name, a.picture, i.subject AS did
FROM atproto_accounts a JOIN identities i ON i.id = a.identity_id WHERE a.user_id = ?;

-- name: AtprotoPicture :one
SELECT picture_type, picture_data FROM atproto_accounts WHERE user_id = ? AND picture = ?;

-- name: StaleAtprotoAccounts :many
SELECT a.identity_id, a.handle, a.checked_at, a.picture, i.subject AS did
FROM atproto_accounts a JOIN identities i ON i.id = a.identity_id JOIN users u ON u.id = a.user_id
WHERE a.checked_at < ? AND u.state = 'active' ORDER BY a.checked_at LIMIT ?;

-- name: SetAtprotoHandle :exec
UPDATE atproto_accounts SET handle = ?, checked_at = ? WHERE identity_id = ?;

-- name: SetAtprotoName :exec
UPDATE atproto_accounts SET name = ? WHERE identity_id = ?;

-- name: SetAtprotoPicture :exec
UPDATE atproto_accounts SET picture = ?, picture_type = ?, picture_data = ? WHERE identity_id = ?;
