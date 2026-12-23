-- name: PackageScan :one
SELECT * FROM package_scans WHERE repo_id = ?;

-- name: SetPackageScan :exec
INSERT INTO package_scans (repo_id, tip, sum) VALUES (?, ?, ?) ON CONFLICT (repo_id) DO UPDATE SET tip = excluded.tip, sum = excluded.sum;

-- name: ClearPackages :exec
DELETE FROM packages WHERE repo_id = ?;

-- name: AddPackage :exec
INSERT INTO packages (repo_id, ecosystem, name, version, file) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: ClearAdvisoryProducts :exec
DELETE FROM advisory_products WHERE advisory_id = ?;

-- name: AddAdvisoryProduct :exec
INSERT INTO advisory_products (advisory_id, ecosystem, name) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: AdvisoryForIndex :one
SELECT * FROM advisories WHERE id = ?;

-- name: AlertCandidates :many
-- Published advisories in public repos that name a package this repo uses, if
-- there is a reason to believe them: anyone can publish one about any package.
-- They count from the same owner, from someone an admin verified, from someone
-- an owner of this repo vouches for, and about Go packages that are that repo.
SELECT v.id, v.products, k.ecosystem, k.name, k.version, k.file
FROM packages k JOIN advisory_products p ON p.ecosystem = k.ecosystem AND p.name = k.name
JOIN advisories v ON v.id = p.advisory_id JOIN repos s ON s.id = v.repo_id JOIN users so ON so.id = s.owner_id
JOIN repos r ON r.id = k.repo_id
WHERE k.repo_id = sqlc.arg(repo_id) AND v.state = 'published' AND s.private = 0 AND s.state = 'active' AND so.state = 'active' AND s.id <> r.id
AND (s.owner_id = r.owner_id OR so.verified_at IS NOT NULL
    OR EXISTS (SELECT 1 FROM vouches w WHERE w.user_id = s.owner_id AND w.by_id IN (SELECT a.user_id FROM repo_access a WHERE a.repo_id = r.id AND a.level >= 3))
    OR (k.ecosystem = 'Go' AND instr(lower(k.name) || '/', lower(CAST(sqlc.arg(host) AS TEXT) || '/' || so.username || '/' || s.name) || '/') = 1))
ORDER BY v.published_at DESC, v.id, k.version LIMIT 1000;

-- name: ReposWithProductsOf :many
SELECT DISTINCT k.repo_id FROM advisory_products p JOIN packages k ON k.ecosystem = p.ecosystem AND k.name = p.name WHERE p.advisory_id = sqlc.arg(advisory_id)
UNION SELECT a.repo_id FROM alerts a WHERE a.advisory_id = sqlc.arg(advisory_id);

-- name: AlertsOf :many
SELECT * FROM alerts WHERE repo_id = ?;

-- name: PutAlert :exec
INSERT INTO alerts (repo_id, advisory_id, package, version, file, patched, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (repo_id, advisory_id) DO UPDATE SET package = excluded.package, version = excluded.version, file = excluded.file, patched = excluded.patched;

-- name: DeleteAlert :exec
DELETE FROM alerts WHERE repo_id = ? AND advisory_id = ?;

-- name: DismissAlert :execrows
UPDATE alerts SET dismissed_at = ? WHERE repo_id = ? AND advisory_id = ?;

-- name: ListAlerts :many
SELECT sqlc.embed(a), v.title, v.severity, v.cvss, s.name AS source, so.username AS source_owner
FROM alerts a JOIN advisories v ON v.id = a.advisory_id JOIN repos s ON s.id = v.repo_id JOIN users so ON so.id = s.owner_id
WHERE a.repo_id = ? AND v.state = 'published' AND s.private = 0 AND s.state = 'active' AND so.state = 'active'
ORDER BY CASE v.severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'moderate' THEN 2 ELSE 3 END, a.created_at DESC, v.id;

-- name: CountAlerts :one
SELECT COUNT(*) FROM alerts a JOIN advisories v ON v.id = a.advisory_id JOIN repos s ON s.id = v.repo_id JOIN users so ON so.id = s.owner_id
WHERE a.repo_id = ? AND a.dismissed_at IS NULL AND v.state = 'published' AND s.private = 0 AND s.state = 'active' AND so.state = 'active';
