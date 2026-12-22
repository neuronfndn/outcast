-- name: CreateOrg :exec
INSERT INTO users (id, username, webauthn_id, kind, created_at) VALUES (?, ?, ?, 'org', ?);

-- name: MemberOf :one
SELECT * FROM members WHERE org_id = ? AND user_id = ?;

-- name: AddMember :exec
INSERT INTO members (org_id, user_id, role, invited_by, created_at, accepted_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: AcceptMember :execrows
UPDATE members SET accepted_at = ? WHERE org_id = ? AND user_id = ? AND accepted_at IS NULL;

-- name: SetMemberRole :execrows
UPDATE members SET role = ? WHERE org_id = ? AND user_id = ?;

-- name: RemoveMember :execrows
DELETE FROM members WHERE org_id = ? AND user_id = ?;

-- name: Members :many
SELECT u.id, u.username, u.avatar, m.role, m.accepted_at FROM members m JOIN users u ON u.id = m.user_id
WHERE m.org_id = ? AND u.state = 'active' ORDER BY m.accepted_at IS NULL, m.role DESC, u.username;

-- name: CountOwners :one
SELECT COUNT(*) FROM members m JOIN users u ON u.id = m.user_id
WHERE m.org_id = ? AND m.role = 3 AND m.accepted_at IS NOT NULL AND u.state = 'active';

-- name: OrgsOf :many
-- Someone's organizations and invitations.
SELECT o.id, o.username, o.avatar, o.verified_at, m.role, m.accepted_at, m.invited_by FROM members m JOIN users o ON o.id = m.org_id
WHERE m.user_id = ? AND o.state = 'active' ORDER BY o.username;

-- name: PublicOrgsOf :many
-- What a visitor without an account may know: verified ones with a public repo.
SELECT o.id, o.username, o.avatar, o.verified_at FROM members m JOIN users o ON o.id = m.org_id
WHERE m.user_id = ? AND m.accepted_at IS NOT NULL AND o.state = 'active' AND o.verified_at IS NOT NULL
AND EXISTS (SELECT 1 FROM repos r WHERE r.owner_id = o.id AND r.state = 'active' AND r.private = 0) ORDER BY o.username;

-- name: OnlyOwnerOf :many
-- Organizations that would have no owner without someone.
SELECT o.username FROM members m JOIN users o ON o.id = m.org_id
WHERE m.user_id = sqlc.arg(user_id) AND m.role = 3 AND m.accepted_at IS NOT NULL AND o.state <> 'deleted'
AND NOT EXISTS (SELECT 1 FROM members x JOIN users w ON w.id = x.user_id
    WHERE x.org_id = m.org_id AND x.user_id <> m.user_id AND x.role = 3 AND x.accepted_at IS NOT NULL AND w.state = 'active')
ORDER BY o.username;

-- name: ClearMembers :exec
DELETE FROM members WHERE org_id = sqlc.arg(id) OR user_id = sqlc.arg(id);

-- name: CountOwned :one
SELECT COUNT(*) FROM members m JOIN users o ON o.id = m.org_id
WHERE m.user_id = ? AND m.role = 3 AND m.accepted_at IS NOT NULL AND o.state <> 'deleted';

-- name: CountMembers :one
SELECT COUNT(*) FROM members WHERE org_id = ?;
