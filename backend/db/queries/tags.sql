-- Unified Tags & Tag Groups (Fase 3.10) — OpenMetadata-style tagging.

-- ============================================================
-- Tag groups
-- ============================================================

-- name: ListTagGroups :many
SELECT g.id, g.slug, g.name, g.description, g.mutually_exclusive, g.is_system, g.sort_order,
       g.created_at, g.updated_at,
       (SELECT count(*) FROM tags t WHERE t.group_id = g.id)::int AS tag_count,
       (SELECT count(*) FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id WHERE t.group_id = g.id)::int AS usage_count
FROM tag_groups g
ORDER BY g.sort_order ASC, g.name ASC;

-- name: GetTagGroupByID :one
SELECT g.id, g.slug, g.name, g.description, g.mutually_exclusive, g.is_system, g.sort_order,
       g.created_at, g.updated_at,
       (SELECT count(*) FROM tags t WHERE t.group_id = g.id)::int AS tag_count,
       (SELECT count(*) FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id WHERE t.group_id = g.id)::int AS usage_count
FROM tag_groups g WHERE g.id = $1;

-- name: GetTagGroupBySlug :one
SELECT id, slug, name, description, mutually_exclusive, is_system, sort_order, created_at, updated_at
FROM tag_groups WHERE slug = lower(@slug::text);

-- name: CreateTagGroup :one
INSERT INTO tag_groups (slug, name, description, mutually_exclusive, is_system, sort_order)
VALUES (@slug, @name, @description, @mutually_exclusive, FALSE, @sort_order)
RETURNING id, slug, name, description, mutually_exclusive, is_system, sort_order, created_at, updated_at;

-- name: UpdateTagGroup :one
UPDATE tag_groups
SET name = @name,
    description = @description,
    mutually_exclusive = @mutually_exclusive,
    sort_order = @sort_order,
    updated_at = now()
WHERE id = @id
RETURNING id, slug, name, description, mutually_exclusive, is_system, sort_order, created_at, updated_at;

-- name: DeleteTagGroup :execrows
DELETE FROM tag_groups WHERE id = $1;

-- ============================================================
-- Tags
-- ============================================================

-- name: ListTags :many
SELECT t.id, t.group_id, g.slug AS group_slug, g.name AS group_name, g.mutually_exclusive, g.sort_order,
       t.slug, t.fqn, t.name, t.description, t.color_key, t.source, t.created_at, t.updated_at,
       (SELECT count(*) FROM tag_assignments ta WHERE ta.tag_id = t.id)::int AS usage_count
FROM tags t
JOIN tag_groups g ON g.id = t.group_id
WHERE (sqlc.narg(group_id)::uuid IS NULL OR t.group_id = sqlc.narg(group_id)::uuid)
  AND (sqlc.narg(group_slug)::text IS NULL OR g.slug = sqlc.narg(group_slug)::text)
  AND (sqlc.narg(q)::text IS NULL OR t.name ILIKE '%' || sqlc.narg(q)::text || '%' OR t.fqn ILIKE '%' || sqlc.narg(q)::text || '%' OR t.slug ILIKE '%' || sqlc.narg(q)::text || '%')
ORDER BY g.sort_order ASC, g.slug ASC, t.name ASC;

-- name: GetTagByID :one
SELECT t.id, t.group_id, g.slug AS group_slug, g.name AS group_name, g.mutually_exclusive,
       t.slug, t.fqn, t.name, t.description, t.color_key, t.source, t.created_at, t.updated_at
FROM tags t JOIN tag_groups g ON g.id = t.group_id
WHERE t.id = $1;

-- name: GetTagByFqn :one
SELECT t.id, t.group_id, g.slug AS group_slug, g.name AS group_name, g.mutually_exclusive,
       t.slug, t.fqn, t.name, t.description, t.color_key, t.source
FROM tags t JOIN tag_groups g ON g.id = t.group_id
WHERE lower(t.fqn) = lower(@fqn::text);

-- name: GetTagByGroupAndSlug :one
SELECT t.id, t.group_id, g.slug AS group_slug, g.name AS group_name, g.mutually_exclusive,
       t.slug, t.fqn, t.name, t.description, t.color_key, t.source
FROM tags t JOIN tag_groups g ON g.id = t.group_id
WHERE t.group_id = @group_id::uuid AND t.slug = @slug::text;

-- name: CreateTag :one
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
VALUES (@group_id, @slug, @fqn, @name, @description, @color_key, @source)
RETURNING id, group_id, slug, fqn, name, description, color_key, source, created_at, updated_at;

-- name: UpdateTag :one
UPDATE tags
SET name = @name,
    description = @description,
    color_key = @color_key,
    updated_at = now()
WHERE id = @id
RETURNING id, group_id, slug, fqn, name, description, color_key, source, created_at, updated_at;

-- name: DeleteTag :execrows
DELETE FROM tags WHERE id = $1;

-- name: UpsertDbtTag :one
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, @slug, 'dbt.' || @slug, @name, '', 'slate', 'dbt'
FROM tag_groups g WHERE g.slug = 'dbt'
ON CONFLICT (fqn) DO UPDATE SET name = tags.name
RETURNING id, group_id, slug, fqn, name, description, color_key, source;

-- name: UpsertGeneralTag :one
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, @slug, 'general.' || @slug, @name, '', 'slate', 'manual'
FROM tag_groups g WHERE g.slug = 'general'
ON CONFLICT (fqn) DO UPDATE SET name = tags.name
RETURNING id, group_id, slug, fqn, name, description, color_key, source;

-- ============================================================
-- Tag assignments
-- ============================================================

-- name: ListTagAssignmentsForAsset :many
SELECT ta.id, ta.asset_id, ta.column_name, ta.tag_id, t.fqn, t.slug AS tag_slug, t.name, t.description AS tag_description,
       t.group_id, g.slug AS group_slug, g.name AS group_name, g.mutually_exclusive, t.color_key, ta.source,
       ta.propagated_from_asset_id, pa.name AS propagated_from_name, ta.created_at
FROM tag_assignments ta
JOIN tags t ON t.id = ta.tag_id
JOIN tag_groups g ON g.id = t.group_id
LEFT JOIN catalog_assets pa ON pa.id = ta.propagated_from_asset_id
WHERE ta.asset_id = $1
ORDER BY g.sort_order ASC, t.name ASC, ta.column_name NULLS FIRST;

-- name: InsertTagAssignment :execrows
INSERT INTO tag_assignments (asset_id, column_name, tag_id, source, propagated_from_asset_id, created_by)
VALUES (@asset_id, @column_name, @tag_id, @source, @propagated_from_asset_id, @created_by)
ON CONFLICT DO NOTHING;

-- name: DeleteTagAssignmentByTarget :execrows
DELETE FROM tag_assignments
WHERE asset_id = @asset_id
  AND COALESCE(column_name, '') = COALESCE(@column_name::text, '')
  AND tag_id = @tag_id;

-- name: DeleteManualTagAssignmentByFqn :execrows
DELETE FROM tag_assignments ta
USING tags t
WHERE ta.tag_id = t.id
  AND ta.asset_id = @asset_id
  AND COALESCE(ta.column_name, '') = COALESCE(@column_name::text, '')
  AND lower(t.fqn) = lower(@fqn::text)
  AND ta.source = 'manual';

-- name: DeletePropagatedTagAssignmentByFqn :execrows
DELETE FROM tag_assignments ta
USING tags t
WHERE ta.tag_id = t.id
  AND ta.asset_id = @asset_id
  AND COALESCE(ta.column_name, '') = COALESCE(@column_name::text, '')
  AND lower(t.fqn) = lower(@fqn::text)
  AND ta.source = 'propagated';

-- name: DeleteTagAssignmentsInGroup :execrows
DELETE FROM tag_assignments ta
USING tags t
WHERE ta.tag_id = t.id
  AND ta.asset_id = @asset_id
  AND COALESCE(ta.column_name, '') = COALESCE(@column_name::text, '')
  AND t.group_id = @group_id::uuid
  AND ta.source <> 'dbt';

-- name: ListTagAssignmentsInGroupForTarget :many
SELECT ta.id, t.id AS tag_id, t.fqn, t.name, t.slug AS tag_slug, g.slug AS group_slug, g.name AS group_name,
       t.color_key, ta.source
FROM tag_assignments ta
JOIN tags t ON t.id = ta.tag_id
JOIN tag_groups g ON g.id = t.group_id
WHERE ta.asset_id = @asset_id
  AND COALESCE(ta.column_name, '') = COALESCE(@column_name::text, '')
  AND t.group_id = @group_id::uuid;

-- name: DeleteManualGeneralTagAssignmentsForTarget :execrows
DELETE FROM tag_assignments ta
USING tags t, tag_groups g
WHERE ta.tag_id = t.id
  AND t.group_id = g.id
  AND g.slug = 'general'
  AND ta.asset_id = @asset_id
  AND COALESCE(ta.column_name, '') = COALESCE(@column_name::text, '')
  AND ta.source = 'manual';

-- name: HasManualTagAssignmentByFqn :one
SELECT EXISTS (
    SELECT 1 FROM tag_assignments ta
    JOIN tags t ON t.id = ta.tag_id
    WHERE ta.asset_id = @asset_id
      AND COALESCE(ta.column_name, '') = COALESCE(@column_name::text, '')
      AND lower(t.fqn) = lower(@fqn::text)
      AND ta.source = 'manual'
)::bool AS exists;

-- name: ListUsageByTag :one
SELECT count(*)::int AS usage_count FROM tag_assignments WHERE tag_id = $1;