-- name: AddAtprotoAccount :exec
INSERT INTO atproto_accounts (identity_id, user_id, handle, checked_at) VALUES (?, ?, ?, ?);

-- name: AtprotoAccount :one
SELECT a.identity_id, a.handle, a.checked_at, i.subject AS did
FROM atproto_accounts a JOIN identities i ON i.id = a.identity_id WHERE a.user_id = ?;

-- name: StaleAtprotoAccounts :many
SELECT a.identity_id, a.handle, a.checked_at, i.subject AS did
FROM atproto_accounts a JOIN identities i ON i.id = a.identity_id JOIN users u ON u.id = a.user_id
WHERE a.checked_at < ? AND u.state = 'active' ORDER BY a.checked_at LIMIT ?;

-- name: SetAtprotoHandle :exec
UPDATE atproto_accounts SET handle = ?, checked_at = ? WHERE identity_id = ?;
