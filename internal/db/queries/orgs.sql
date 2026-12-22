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
SELECT o.id, o.username, o.avatar, o.verified_at, m.role, m.accepted_at, m.invited_by, m.shown FROM members m JOIN users o ON o.id = m.org_id
WHERE m.user_id = ? AND o.state = 'active' ORDER BY o.username;

-- name: PublicOrgsOf :many
-- Organizations that someone shows being a member of.
SELECT o.username, o.avatar FROM members m JOIN public_orgs o ON o.id = m.org_id
WHERE m.user_id = sqlc.arg(user_id) AND m.accepted_at IS NOT NULL AND m.shown = 1
AND NOT EXISTS (SELECT 1 FROM affiliates a WHERE a.org_id = m.org_id AND a.user_id = m.user_id AND a.accepted_at IS NOT NULL)
ORDER BY o.username;

-- name: SetMemberShown :execrows
UPDATE members SET shown = ? WHERE org_id = ? AND user_id = ? AND accepted_at IS NOT NULL;

-- name: PublicAffiliationsOf :many
SELECT o.username, o.avatar, a.title, a.by_name FROM affiliates a JOIN public_orgs o ON o.id = a.org_id
WHERE a.user_id = ? AND a.accepted_at IS NOT NULL ORDER BY a.by_name DESC, o.username;

-- name: AffiliationsByName :many
-- What stands beside the names of some people.
SELECT a.user_id, o.username, o.avatar, a.title FROM affiliates a JOIN public_orgs o ON o.id = a.org_id
WHERE a.by_name = 1 AND a.user_id IN (sqlc.slice(ids));

-- name: AffiliationsOf :many
-- Someone's affiliations and requests to agree to one.
SELECT o.id, o.username, o.avatar, a.title, a.accepted_at, a.by_name FROM affiliates a JOIN users o ON o.id = a.org_id
WHERE a.user_id = ? AND o.state = 'active' AND o.verified_at IS NOT NULL ORDER BY o.username;

-- name: Affiliates :many
SELECT u.id, u.username, u.avatar, a.title, a.accepted_at FROM affiliates a JOIN users u ON u.id = a.user_id
WHERE a.org_id = ? AND u.state = 'active' ORDER BY a.accepted_at IS NULL, u.username;

-- name: CountAffiliates :one
SELECT COUNT(*) FROM affiliates WHERE org_id = ?;

-- name: AddAffiliate :exec
INSERT INTO affiliates (org_id, user_id, title, created_at) VALUES (?, ?, ?, ?);

-- name: AcceptAffiliate :execrows
-- The title is the one they saw. The first affiliation goes beside the name.
UPDATE affiliates SET accepted_at = sqlc.arg(accepted_at),
    by_name = NOT EXISTS (SELECT 1 FROM affiliates b WHERE b.user_id = sqlc.arg(user_id) AND b.by_name = 1)
WHERE affiliates.org_id = sqlc.arg(org_id) AND affiliates.user_id = sqlc.arg(user_id) AND affiliates.title = sqlc.arg(title) AND affiliates.accepted_at IS NULL;

-- name: RemoveAffiliate :execrows
DELETE FROM affiliates WHERE org_id = ? AND user_id = ?;

-- name: ClearByName :exec
UPDATE affiliates SET by_name = 0 WHERE user_id = ? AND by_name = 1;

-- name: HideByName :execrows
UPDATE affiliates SET by_name = 0 WHERE org_id = ? AND user_id = ?;

-- name: SetByName :execrows
UPDATE affiliates SET by_name = 1 WHERE org_id = ? AND user_id = ? AND accepted_at IS NOT NULL;

-- name: ClearAffiliates :exec
DELETE FROM affiliates WHERE org_id = sqlc.arg(id) OR user_id = sqlc.arg(id);

-- name: IsPublicOrg :one
SELECT EXISTS (SELECT 1 FROM public_orgs WHERE id = ?);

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
