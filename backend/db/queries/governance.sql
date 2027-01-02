-- Fase 2 — Governance: glossary terms, links, classifications, approvals, scorecard.

-- ============================================================
-- Glossary groups
-- ============================================================

-- name: ListGlossaryGroups :many
SELECT g.id, g.slug, g.name, g.description, g.color_key, g.is_system, g.sort_order,
       g.created_at, g.updated_at,
       (SELECT count(*) FROM business_glossary_terms t WHERE t.group_id = g.id)::int AS term_count,
       (SELECT count(*) FROM asset_glossary_links l JOIN business_glossary_terms t ON t.id = l.term_id WHERE t.group_id = g.id)::int AS usage_count
FROM glossary_groups g
ORDER BY g.sort_order ASC, g.name ASC;

-- name: GetGlossaryGroup :one
SELECT id, slug, name, description, color_key, is_system, sort_order, created_at, updated_at
FROM glossary_groups WHERE id = $1;

-- name: GetGlossaryGroupBySlug :one
SELECT id, slug, name, description, color_key, is_system, sort_order, created_at, updated_at
FROM glossary_groups WHERE slug = $1;

-- name: CreateGlossaryGroup :one
INSERT INTO glossary_groups (slug, name, description, color_key, is_system, sort_order, created_by)
VALUES (@slug, @name, @description, @color_key, false, @sort_order, @created_by)
RETURNING id, slug, name, description, color_key, is_system, sort_order, created_at, updated_at;

-- name: UpdateGlossaryGroup :one
UPDATE glossary_groups
SET name = @name,
    description = @description,
    color_key = @color_key,
    sort_order = @sort_order,
    updated_at = now()
WHERE id = @id
RETURNING id, slug, name, description, color_key, is_system, sort_order, created_at, updated_at;

-- name: DeleteGlossaryGroup :execrows
DELETE FROM glossary_groups WHERE id = $1 AND is_system = false;

-- ============================================================
-- Glossary terms
-- ============================================================

-- name: CreateGlossaryTerm :one
INSERT INTO business_glossary_terms (slug, name, definition, synonyms, domain_id, group_id, status, owner_user_id, steward_user_id, created_by)
VALUES (@slug, @name, @definition, @synonyms, @domain_id, @group_id, @status, @owner_user_id, @steward_user_id, @created_by)
RETURNING id, slug, name, definition, synonyms, domain_id, group_id, status, owner_user_id, steward_user_id, version, created_by, created_at, updated_at;

-- name: GetGlossaryTerm :one
SELECT t.id, t.slug, t.name, t.definition, t.synonyms, t.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       t.group_id, g.slug AS group_slug, g.name AS group_name, g.color_key AS group_color_key,
       t.status, t.owner_user_id, ou.display_name AS owner_name, t.steward_user_id, su.display_name AS steward_name,
       t.version, t.created_by, t.created_at, t.updated_at
FROM business_glossary_terms t
JOIN domains d ON d.id = t.domain_id
LEFT JOIN glossary_groups g ON g.id = t.group_id
LEFT JOIN users ou ON ou.id = t.owner_user_id
LEFT JOIN users su ON su.id = t.steward_user_id
WHERE t.id = $1;

-- name: GetGlossaryTermForUpdate :one
SELECT id, slug, name, definition, synonyms, domain_id, group_id, status, owner_user_id, steward_user_id, version, created_by, created_at, updated_at
FROM business_glossary_terms WHERE id = $1 FOR UPDATE;

-- name: GetGlossaryTermBySlug :one
SELECT id FROM business_glossary_terms WHERE slug = $1;

-- name: ApplyGlossaryUpdate :one
UPDATE business_glossary_terms
SET name = @name, definition = @definition, synonyms = @synonyms,
    owner_user_id = @owner_user_id, steward_user_id = @steward_user_id,
    version = version + 1, updated_at = now()
WHERE id = @id
RETURNING id, slug, name, definition, synonyms, domain_id, group_id, status, owner_user_id, steward_user_id, version, created_by, created_at, updated_at;

-- name: UpdateGlossaryTermDirect :one
UPDATE business_glossary_terms
SET name = @name,
    definition = @definition,
    synonyms = @synonyms,
    domain_id = @domain_id,
    group_id = @group_id,
    status = @status,
    owner_user_id = @owner_user_id,
    steward_user_id = @steward_user_id,
    version = version + 1,
    updated_at = now()
WHERE id = @id
RETURNING id;

-- name: DeleteGlossaryTerm :execrows
DELETE FROM business_glossary_terms WHERE id = $1;

-- name: SetGlossaryTermStatus :one
UPDATE business_glossary_terms
SET status = @status, updated_at = now()
WHERE id = @id
RETURNING id, slug, name, definition, synonyms, domain_id, group_id, status, owner_user_id, steward_user_id, version, created_by, created_at, updated_at;

-- name: ListGlossaryTerms :many
SELECT t.id, t.slug, t.name, t.definition, t.synonyms, t.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       t.group_id, g.slug AS group_slug, g.name AS group_name, g.color_key AS group_color_key,
       t.status, t.owner_user_id, ou.display_name AS owner_name, t.steward_user_id, su.display_name AS steward_name,
       (SELECT count(*) FROM asset_glossary_links l WHERE l.term_id = t.id)::int AS usage_count,
       t.version, t.created_at, t.updated_at
FROM business_glossary_terms t
JOIN domains d ON d.id = t.domain_id
LEFT JOIN glossary_groups g ON g.id = t.group_id
LEFT JOIN users ou ON ou.id = t.owner_user_id
LEFT JOIN users su ON su.id = t.steward_user_id
WHERE (sqlc.arg(include_all)::bool OR t.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL
       OR t.id IN (SELECT bm.id FROM business_glossary_terms bm WHERE bm.name ||| sqlc.narg(q)::text OR bm.definition ||| sqlc.narg(q)::text OR bm.slug ||| sqlc.narg(q)::text)
       OR t.name ILIKE '%' || sqlc.narg(q)::text || '%' OR t.slug ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(status)::text IS NULL OR t.status = sqlc.narg(status)::text)
  AND (sqlc.narg(group_filter)::text IS NULL OR lower(COALESCE(g.slug, '')) = lower(sqlc.narg(group_filter)::text) OR g.id::text = sqlc.narg(group_filter)::text)
ORDER BY t.name ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountGlossaryTerms :one
SELECT count(*)::int AS total
FROM business_glossary_terms t
JOIN domains d ON d.id = t.domain_id
LEFT JOIN glossary_groups g ON g.id = t.group_id
WHERE (sqlc.arg(include_all)::bool OR t.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL
       OR t.id IN (SELECT bm.id FROM business_glossary_terms bm WHERE bm.name ||| sqlc.narg(q)::text OR bm.definition ||| sqlc.narg(q)::text OR bm.slug ||| sqlc.narg(q)::text)
       OR t.name ILIKE '%' || sqlc.narg(q)::text || '%' OR t.slug ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(status)::text IS NULL OR t.status = sqlc.narg(status)::text)
  AND (sqlc.narg(group_filter)::text IS NULL OR lower(COALESCE(g.slug, '')) = lower(sqlc.narg(group_filter)::text) OR g.id::text = sqlc.narg(group_filter)::text);

-- name: ListGlossaryTermsILike :many
SELECT t.id, t.slug, t.name, t.definition, t.synonyms, t.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       t.group_id, g.slug AS group_slug, g.name AS group_name, g.color_key AS group_color_key,
       t.status, t.owner_user_id, ou.display_name AS owner_name, t.steward_user_id, su.display_name AS steward_name,
       (SELECT count(*) FROM asset_glossary_links l WHERE l.term_id = t.id)::int AS usage_count,
       t.version, t.created_at, t.updated_at
FROM business_glossary_terms t
JOIN domains d ON d.id = t.domain_id
LEFT JOIN glossary_groups g ON g.id = t.group_id
LEFT JOIN users ou ON ou.id = t.owner_user_id
LEFT JOIN users su ON su.id = t.steward_user_id
WHERE (sqlc.arg(include_all)::bool OR t.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL OR t.name ILIKE '%' || sqlc.narg(q)::text || '%' OR t.definition ILIKE '%' || sqlc.narg(q)::text || '%' OR t.slug ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(status)::text IS NULL OR t.status = sqlc.narg(status)::text)
  AND (sqlc.narg(group_filter)::text IS NULL OR lower(COALESCE(g.slug, '')) = lower(sqlc.narg(group_filter)::text) OR g.id::text = sqlc.narg(group_filter)::text)
ORDER BY t.name ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountGlossaryTermsILike :one
SELECT count(*)::int AS total
FROM business_glossary_terms t
JOIN domains d ON d.id = t.domain_id
LEFT JOIN glossary_groups g ON g.id = t.group_id
WHERE (sqlc.arg(include_all)::bool OR t.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL OR t.name ILIKE '%' || sqlc.narg(q)::text || '%' OR t.definition ILIKE '%' || sqlc.narg(q)::text || '%' OR t.slug ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(status)::text IS NULL OR t.status = sqlc.narg(status)::text)
  AND (sqlc.narg(group_filter)::text IS NULL OR lower(COALESCE(g.slug, '')) = lower(sqlc.narg(group_filter)::text) OR g.id::text = sqlc.narg(group_filter)::text);

-- ============================================================
-- Asset glossary links
-- ============================================================

-- name: InsertAssetGlossaryLink :one
INSERT INTO asset_glossary_links (term_id, asset_id, column_name, created_by)
VALUES (@term_id, @asset_id, @column_name, @created_by)
ON CONFLICT DO NOTHING
RETURNING id, term_id, asset_id, column_name, created_by, created_at;

-- name: GetAssetGlossaryLinkByKey :one
SELECT id, term_id, asset_id, column_name, created_by, created_at
FROM asset_glossary_links
WHERE term_id = @term_id AND asset_id = @asset_id AND COALESCE(column_name, '') = COALESCE(@column_name::text, '');

-- name: DeleteAssetGlossaryLink :execrows
DELETE FROM asset_glossary_links WHERE id = $1 AND term_id = $2;

-- name: GetAssetGlossaryLink :one
SELECT id, term_id, asset_id, column_name FROM asset_glossary_links WHERE id = $1;

-- name: ListLinksForTerm :many
SELECT l.id, l.term_id, l.asset_id, l.column_name, a.asset_key, a.name AS asset_name, a.domain_id, d.slug AS domain_slug,
       a.asset_type, l.created_at
FROM asset_glossary_links l
JOIN catalog_assets a ON a.id = l.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE l.term_id = $1
ORDER BY a.asset_key, l.column_name NULLS FIRST;

-- name: ListGlossaryTermsForAsset :many
SELECT l.id AS link_id, l.column_name, t.id AS term_id, t.slug, t.name, t.status, t.domain_id, d.slug AS domain_slug
FROM asset_glossary_links l
JOIN business_glossary_terms t ON t.id = l.term_id
JOIN domains d ON d.id = t.domain_id
WHERE l.asset_id = $1
ORDER BY t.name, l.column_name NULLS FIRST;

-- name: ColumnExists :one
SELECT EXISTS (SELECT 1 FROM catalog_columns WHERE asset_id = @asset_id AND lower(name) = lower(@column_name))::bool AS exists;

-- ============================================================
-- Classifications
-- ============================================================

-- name: GetClassificationByCode :one
SELECT id, code, name, description, severity, color_key FROM classifications WHERE code = $1;

-- name: InsertAssetClassification :execrows
INSERT INTO asset_classifications (asset_id, column_name, classification_id, source, propagated_from_asset_id, created_by)
VALUES (@asset_id, @column_name, @classification_id, @source, @propagated_from_asset_id, @created_by)
ON CONFLICT DO NOTHING;

-- name: DeleteManualAssetClassification :execrows
DELETE FROM asset_classifications
WHERE asset_id = @asset_id AND COALESCE(column_name, '') = COALESCE(@column_name::text, '') AND classification_id = @classification_id AND source = 'manual';

-- name: ListAssetClassifications :many
SELECT c.id, c.asset_id, c.column_name, c.classification_id, cl.code AS classification_code, cl.name AS classification_name,
       cl.severity, cl.color_key, c.source, c.propagated_from_asset_id, pa.name AS propagated_from_name, c.created_by, c.created_at
FROM asset_classifications c
JOIN classifications cl ON cl.id = c.classification_id
LEFT JOIN catalog_assets pa ON pa.id = c.propagated_from_asset_id
WHERE c.asset_id = $1
ORDER BY cl.severity DESC, c.column_name NULLS FIRST;

-- name: HasManualClassification :one
SELECT EXISTS (
    SELECT 1 FROM asset_classifications
    WHERE asset_id = @asset_id AND COALESCE(column_name, '') = COALESCE(@column_name::text, '')
      AND classification_id = @classification_id AND source = 'manual'
)::bool AS exists;

-- ============================================================
-- Approval requests & steps
-- ============================================================

-- name: CreateApprovalRequest :one
INSERT INTO approval_requests (request_type, target_type, target_id, domain_id, status, base_version, payload, requested_by)
VALUES (@request_type, @target_type, @target_id, @domain_id, @status, @base_version, @payload, @requested_by)
RETURNING id, request_type, target_type, target_id, domain_id, status, base_version, payload, requested_by, decided_at, created_at, updated_at;

-- name: CreateApprovalStep :one
INSERT INTO approval_steps (request_id, step_order, required_role, status)
VALUES (@request_id, @step_order, @required_role, @status)
RETURNING id, request_id, step_order, required_role, status, decided_by, comment, decided_at;

-- name: HasActiveApprovalRequest :one
SELECT EXISTS (
    SELECT 1 FROM approval_requests
    WHERE target_id = @target_id AND request_type = @request_type
      AND status IN ('pending_steward', 'pending_owner')
)::bool AS exists;

-- name: GetApprovalRequest :one
SELECT r.id, r.request_type, r.target_type, r.target_id, r.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       r.status, r.base_version, r.payload, r.requested_by, u.display_name AS requested_by_name, u.email AS requested_by_email,
       r.decided_at, r.created_at, r.updated_at
FROM approval_requests r
JOIN domains d ON d.id = r.domain_id
JOIN users u ON u.id = r.requested_by
WHERE r.id = $1;

-- name: GetApprovalRequestForUpdate :one
SELECT id, request_type, target_type, target_id, domain_id, status, base_version, payload, requested_by, decided_at, created_at, updated_at
FROM approval_requests WHERE id = $1 FOR UPDATE;

-- name: ListApprovalSteps :many
SELECT s.id, s.request_id, s.step_order, s.required_role, s.status, s.decided_by, u.display_name AS decided_by_name,
       s.comment, s.decided_at
FROM approval_steps s
LEFT JOIN users u ON u.id = s.decided_by
WHERE s.request_id = $1
ORDER BY s.step_order ASC;

-- name: DecideApprovalStep :one
UPDATE approval_steps
SET status = @status, decided_by = @decided_by, comment = @comment, decided_at = now()
WHERE request_id = @request_id AND step_order = @step_order
RETURNING id, request_id, step_order, required_role, status, decided_by, comment, decided_at;

-- name: SkipPendingApprovalSteps :execrows
UPDATE approval_steps
SET status = 'skipped', decided_at = now()
WHERE request_id = $1 AND status = 'pending';

-- name: UpdateApprovalRequestStatus :one
UPDATE approval_requests
SET status = @status, decided_at = @decided_at, updated_at = now()
WHERE id = @id
RETURNING id, request_type, target_type, target_id, domain_id, status, base_version, payload, requested_by, decided_at, created_at, updated_at;

-- name: ListApprovalRequests :many
SELECT r.id, r.request_type, r.target_type, r.target_id, r.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       r.status, r.base_version, r.payload, r.requested_by, u.display_name AS requested_by_name,
       r.decided_at, r.created_at, r.updated_at,
       COALESCE((SELECT s.step_order FROM approval_steps s WHERE s.request_id = r.id AND s.status = 'pending' ORDER BY s.step_order LIMIT 1), 0)::int AS step_no,
       COALESCE((SELECT s.required_role FROM approval_steps s WHERE s.request_id = r.id AND s.status = 'pending' ORDER BY s.step_order LIMIT 1), '')::text AS required_role,
       COALESCE(
         CASE WHEN r.target_type = 'glossary_term' THEN (SELECT t.name FROM business_glossary_terms t WHERE t.id = r.target_id)
              ELSE (SELECT a.name FROM catalog_assets a WHERE a.id = r.target_id) END,
         ''
       )::text AS target_name,
       count(*) OVER()::int AS total
FROM approval_requests r
JOIN domains d ON d.id = r.domain_id
JOIN users u ON u.id = r.requested_by
WHERE (sqlc.arg(include_all)::bool OR r.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status)::text)
  AND (sqlc.narg(pending_only)::bool IS NOT TRUE OR r.status IN ('pending_steward', 'pending_owner'))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(mine_user)::uuid IS NULL OR r.requested_by = sqlc.narg(mine_user)::uuid)
ORDER BY r.created_at DESC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: ListActionableApprovalRequests :many
SELECT r.id, r.request_type, r.target_type, r.target_id, r.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       r.status, r.base_version, r.payload, r.requested_by, u.display_name AS requested_by_name,
       r.decided_at, r.created_at, r.updated_at,
       COALESCE((SELECT s.step_order FROM approval_steps s WHERE s.request_id = r.id AND s.status = 'pending' ORDER BY s.step_order LIMIT 1), 0)::int AS step_no,
       COALESCE((SELECT s.required_role FROM approval_steps s WHERE s.request_id = r.id AND s.status = 'pending' ORDER BY s.step_order LIMIT 1), '')::text AS required_role,
       COALESCE(
         CASE WHEN r.target_type = 'glossary_term' THEN (SELECT t.name FROM business_glossary_terms t WHERE t.id = r.target_id)
              ELSE (SELECT a.name FROM catalog_assets a WHERE a.id = r.target_id) END,
         ''
       )::text AS target_name,
       count(*) OVER()::int AS total
FROM approval_requests r
JOIN domains d ON d.id = r.domain_id
JOIN users u ON u.id = r.requested_by
WHERE (sqlc.arg(include_all)::bool OR r.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status)::text)
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(mine_user)::uuid IS NULL OR r.requested_by = sqlc.narg(mine_user)::uuid)
  AND (
    (r.status = 'pending_steward' AND (
        sqlc.arg(is_admin)::bool
        OR EXISTS (
            SELECT 1 FROM user_role_bindings b JOIN roles ro ON ro.id = b.role_id
            WHERE b.user_id = sqlc.arg(actor_user)::uuid AND ro.name = 'data_steward'
              AND (b.domain_id IS NULL OR b.domain_id = r.domain_id)
        )
    ))
    OR
    (r.status = 'pending_owner' AND (
        sqlc.arg(is_admin)::bool
        OR EXISTS (
            SELECT 1 FROM user_role_bindings b JOIN roles ro ON ro.id = b.role_id
            WHERE b.user_id = sqlc.arg(actor_user)::uuid AND ro.name = 'data_owner'
              AND (b.domain_id IS NULL OR b.domain_id = r.domain_id)
        )
    ))
  )
ORDER BY r.created_at DESC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- ============================================================
-- Governance on catalog assets
-- ============================================================

-- name: UpdateAssetGovernance :one
UPDATE catalog_assets
SET certification_status = @certification_status,
    tier = @tier,
    owner_user_id = @owner_user_id,
    steward_user_id = @steward_user_id,
    updated_at = now()
WHERE id = @id
RETURNING id, certification_status, tier, owner_user_id, steward_user_id;

-- name: GetAssetGovernance :one
SELECT a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug AS domain_slug,
       a.certification_status, a.tier, a.owner_user_id, ou.display_name AS owner_name,
       a.steward_user_id, su.display_name AS steward_name, a.description
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
LEFT JOIN users ou ON ou.id = a.owner_user_id
LEFT JOIN users su ON su.id = a.steward_user_id
WHERE a.id = $1;

-- name: ListGovernanceUsers :many
SELECT id, email, display_name, is_active FROM users WHERE is_active = TRUE OR email LIKE '%@placeholder.local' ORDER BY display_name ASC;

-- ============================================================
-- Scorecard
-- ============================================================

-- name: GovernanceScorecard :one
SELECT
    count(*)::int AS assets_total,
    COALESCE(round(100.0 * count(*) FILTER (WHERE a.description <> '') / NULLIF(count(*), 0)), 0)::float8 AS with_description_pct,
    COALESCE(round(100.0 * count(*) FILTER (WHERE COALESCE(a.owner_user_id, d.default_owner_user_id) IS NOT NULL) / NULLIF(count(*), 0)), 0)::float8 AS with_owner_pct,
    COALESCE(round(100.0 * count(*) FILTER (WHERE COALESCE(a.steward_user_id, d.default_steward_user_id) IS NOT NULL) / NULLIF(count(*), 0)), 0)::float8 AS with_steward_pct,
    COALESCE(round(100.0 * count(*) FILTER (WHERE a.certification_status = 'verified') / NULLIF(count(*), 0)), 0)::float8 AS verified_pct
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_id)::uuid IS NULL OR a.domain_id = sqlc.narg(domain_id)::uuid);

-- name: ScorecardExtras :one
SELECT
    (SELECT count(DISTINCT ac.asset_id)::int FROM asset_classifications ac
       JOIN classifications cl ON cl.id = ac.classification_id
       JOIN catalog_assets a ON a.id = ac.asset_id
      WHERE cl.code = 'pii'
        AND (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
        AND (sqlc.narg(domain_id)::uuid IS NULL OR a.domain_id = sqlc.narg(domain_id)::uuid)
    ) AS pii_assets_count,
    (SELECT count(*)::int FROM business_glossary_terms t
      WHERE t.status = 'approved'
        AND (sqlc.arg(include_all)::bool OR t.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
        AND (sqlc.narg(domain_id)::uuid IS NULL OR t.domain_id = sqlc.narg(domain_id)::uuid)
    ) AS approved_terms_count,
    (SELECT count(*)::int FROM approval_requests r
      WHERE r.status IN ('pending_steward', 'pending_owner')
        AND (sqlc.arg(include_all)::bool OR r.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
        AND (sqlc.narg(domain_id)::uuid IS NULL OR r.domain_id = sqlc.narg(domain_id)::uuid)
    ) AS pending_approvals_count;

-- ============================================================
-- Propagation helpers
-- ============================================================

-- name: DownstreamAssetIDs :many
WITH RECURSIVE down AS (
    SELECT e.target_asset_id AS asset_id
    FROM lineage_edges e
    WHERE e.source_asset_id = @asset_id
    UNION
    SELECT e.target_asset_id
    FROM lineage_edges e
    JOIN down ON e.source_asset_id = down.asset_id
)
SELECT DISTINCT asset_id FROM down;

-- name: DownstreamColumnPairs :many
WITH RECURSIVE down AS (
    SELECT e.to_asset_id AS asset_id, e.to_column AS column_name
    FROM lineage_column_edges e
    WHERE e.from_asset_id = @asset_id AND e.from_column = @column_name
    UNION
    SELECT e.to_asset_id, e.to_column
    FROM lineage_column_edges e
    JOIN down ON e.from_asset_id = down.asset_id AND e.from_column = down.column_name
)
SELECT DISTINCT asset_id, column_name FROM down;
