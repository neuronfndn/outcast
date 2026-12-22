-- name: CreateUser :exec
INSERT INTO users (id, username, webauthn_id, is_admin, created_at) VALUES (?, ?, ?, ?, ?);

-- name: UserByID :one
SELECT * FROM users WHERE id = ?;

-- name: UserByName :one
SELECT * FROM users WHERE username = ?;

-- name: UserByWebauthnID :one
SELECT * FROM users WHERE webauthn_id = ?;

-- name: ListUsers :many
SELECT * FROM users WHERE username > sqlc.arg(after) AND state <> 'deleted' ORDER BY username LIMIT sqlc.arg(n);

-- name: CountActiveAdmins :one
SELECT COUNT(*) FROM users WHERE is_admin = 1 AND state = 'active';

-- name: SetUserAdmin :exec
UPDATE users SET is_admin = ? WHERE id = ?;

-- name: SetUserState :exec
UPDATE users SET state = ?, deleted_at = ? WHERE id = ?;

-- name: SetUserLimits :exec
UPDATE users SET max_repos = ?, max_bytes = ? WHERE id = ?;

-- name: CreateIdentity :exec
INSERT INTO identities (id, user_id, type, subject, created_at) VALUES (?, ?, ?, ?, ?);

-- name: DeleteIdentity :execrows
DELETE FROM identities WHERE id = ? AND user_id = ?;

-- name: DeleteUserIdentities :exec
DELETE FROM identities WHERE user_id = ?;

-- name: CreatePasskey :exec
INSERT INTO passkeys (identity_id, name, credential) VALUES (?, ?, ?);

-- name: ListPasskeys :many
SELECT i.id, i.subject, i.created_at, p.name, p.credential, p.last_used_at
FROM passkeys p JOIN identities i ON i.id = p.identity_id WHERE i.user_id = ? ORDER BY i.created_at, i.id;

-- name: TouchPasskey :exec
UPDATE passkeys SET credential = ?, last_used_at = ?
WHERE identity_id = (SELECT id FROM identities WHERE type = 'passkey' AND subject = ?);

-- name: CreateRecoveryCode :exec
INSERT INTO recovery_codes (user_id, hash) VALUES (?, ?);

-- name: UseRecoveryCode :execrows
UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND hash = ? AND used_at IS NULL;

-- name: DeleteRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = ?;

-- name: CountRecoveryCodes :one
SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL;

-- name: AddEmail :exec
INSERT INTO emails (id, user_id, address, created_at) VALUES (?, ?, ?, ?);

-- name: ListEmails :many
SELECT * FROM emails WHERE user_id = ? ORDER BY address;

-- name: VerifyEmail :execrows
UPDATE emails SET verified_at = ? WHERE id = ? AND user_id = ?;

-- name: DeleteEmail :execrows
DELETE FROM emails WHERE id = ? AND user_id = ?;

-- name: DeleteUserEmails :exec
DELETE FROM emails WHERE user_id = ?;

-- name: UserByVerifiedEmail :one
SELECT u.* FROM users u JOIN emails e ON e.user_id = u.id
WHERE e.address = ? AND e.verified_at IS NOT NULL AND u.state = 'active' AND u.kind = 'person';

-- name: CreateSession :exec
INSERT INTO sessions (hash, user_id, created_at, expires_at, passkey_at, recovery) VALUES (?, ?, ?, ?, ?, ?);

-- name: SessionUser :one
SELECT sqlc.embed(s), sqlc.embed(u) FROM sessions s JOIN users u ON u.id = s.user_id
WHERE s.hash = ? AND s.expires_at > ? AND u.state = 'active' AND u.kind = 'person';

-- name: MarkSessionPasskey :exec
UPDATE sessions SET passkey_at = ?, recovery = 0 WHERE hash = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE hash = ?;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = ? AND hash <> sqlc.arg(keep);

-- name: CreateCeremony :exec
INSERT INTO ceremonies (hash, kind, user_id, data, expires_at) VALUES (?, ?, ?, ?, ?);

-- name: TakeCeremony :one
DELETE FROM ceremonies WHERE hash = ? AND kind = ? RETURNING *;

-- name: CreateInvite :exec
INSERT INTO invites (id, hash, created_by, note, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: OpenInvite :one
SELECT i.* FROM invites i JOIN users u ON u.id = i.created_by
WHERE i.hash = ? AND i.used_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > ? AND u.state = 'active';

-- name: UseInvite :execrows
UPDATE invites SET used_at = ?, used_by = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL;

-- name: RevokeInvite :execrows
UPDATE invites SET revoked_at = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL;

-- name: InviteByID :one
SELECT * FROM invites WHERE id = ?;

-- name: ListInvites :many
SELECT sqlc.embed(i), c.username AS creator, u.username AS used_by_name
FROM invites i JOIN users c ON c.id = i.created_by LEFT JOIN users u ON u.id = i.used_by
ORDER BY i.created_at DESC, i.id LIMIT 200;

-- name: ListUserInvites :many
SELECT * FROM invites WHERE created_by = ? ORDER BY created_at DESC, id LIMIT 200;

-- name: CountOpenInvites :one
SELECT COUNT(*) FROM invites WHERE created_by = ? AND used_at IS NULL AND revoked_at IS NULL AND expires_at > ?;

-- name: CreateLink :exec
INSERT INTO links (hash, kind, user_id, email_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: OpenLink :one
SELECT * FROM links WHERE hash = ? AND kind = ? AND expires_at > ?;

-- name: TakeLink :one
DELETE FROM links WHERE hash = ? AND kind = ? AND expires_at > ? RETURNING *;

-- name: CountLinks :one
SELECT COUNT(*) FROM links WHERE kind = ? AND expires_at > ?;

-- name: DeleteLinks :exec
DELETE FROM links WHERE kind = ?;

-- name: DeleteUserLinks :exec
DELETE FROM links WHERE kind = ? AND user_id = ?;

-- name: CreateSSHKey :exec
INSERT INTO ssh_keys (id, user_id, name, fingerprint, public_key, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: ListSSHKeys :many
SELECT * FROM ssh_keys WHERE user_id = ? ORDER BY created_at, id;

-- name: DeleteSSHKey :execrows
DELETE FROM ssh_keys WHERE id = ? AND user_id = ?;

-- name: DeleteUserSSHKeys :exec
DELETE FROM ssh_keys WHERE user_id = ?;

-- name: SSHKeyUser :one
SELECT sqlc.embed(k), sqlc.embed(u) FROM ssh_keys k JOIN users u ON u.id = k.user_id
WHERE k.fingerprint = ? AND u.state = 'active' AND u.kind = 'person';

-- name: TouchSSHKey :exec
UPDATE ssh_keys SET last_used_at = ? WHERE id = ?;

-- name: CreateToken :exec
INSERT INTO access_tokens (id, user_id, name, hash, scope, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListTokens :many
SELECT * FROM access_tokens WHERE user_id = ? ORDER BY created_at, id;

-- name: DeleteToken :execrows
DELETE FROM access_tokens WHERE id = ? AND user_id = ?;

-- name: DeleteUserTokens :exec
DELETE FROM access_tokens WHERE user_id = ?;

-- name: TokenUser :one
SELECT sqlc.embed(t), sqlc.embed(u) FROM access_tokens t JOIN users u ON u.id = t.user_id
WHERE t.hash = ? AND (t.expires_at IS NULL OR t.expires_at > sqlc.arg(now)) AND u.state = 'active' AND u.kind = 'person';

-- name: TouchToken :exec
UPDATE access_tokens SET last_used_at = ? WHERE id = ?;

-- name: InsertAudit :exec
INSERT INTO audit_log (actor_id, actor_name, action, target, detail, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: ListAudit :many
SELECT * FROM audit_log WHERE id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(n);

-- name: CreateNotice :exec
INSERT INTO notices (id, user_id, body, created_at) VALUES (?, ?, ?, ?);

-- name: ListNotices :many
SELECT * FROM notices WHERE user_id = ? ORDER BY created_at DESC, id;

-- name: DeleteNotice :exec
DELETE FROM notices WHERE id = ? AND user_id = ?;

-- name: PruneSessions :exec
DELETE FROM sessions WHERE expires_at < ?;

-- name: PruneCeremonies :exec
DELETE FROM ceremonies WHERE expires_at < ?;

-- name: PruneLinks :exec
DELETE FROM links WHERE expires_at < ?;
