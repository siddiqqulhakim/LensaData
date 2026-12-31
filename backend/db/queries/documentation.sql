-- name: ListDocumentationItemsByTarget :many
SELECT d.id, d.target_type, d.target_id, d.doc_type, d.title, d.description,
       d.content_text, d.content_json, d.file_path, d.file_name, d.file_size_bytes, d.mime_type,
       d.sort_order, d.created_by, d.updated_by, d.created_at, d.updated_at,
       COALESCE(uc.display_name, '') AS created_by_name,
       COALESCE(uu.display_name, '') AS updated_by_name
FROM documentation_items d
LEFT JOIN users uc ON uc.id = d.created_by
LEFT JOIN users uu ON uu.id = d.updated_by
WHERE d.target_type = sqlc.arg(target_type)
  AND d.target_id = sqlc.arg(target_id)
ORDER BY d.sort_order ASC, d.created_at ASC;

-- name: GetDocumentationItemByID :one
SELECT d.id, d.target_type, d.target_id, d.doc_type, d.title, d.description,
       d.content_text, d.content_json, d.file_path, d.file_name, d.file_size_bytes, d.mime_type,
       d.sort_order, d.created_by, d.updated_by, d.created_at, d.updated_at,
       COALESCE(uc.display_name, '') AS created_by_name,
       COALESCE(uu.display_name, '') AS updated_by_name
FROM documentation_items d
LEFT JOIN users uc ON uc.id = d.created_by
LEFT JOIN users uu ON uu.id = d.updated_by
WHERE d.id = sqlc.arg(id);

-- name: CreateDocumentationItem :one
INSERT INTO documentation_items (
    target_type, target_id, doc_type, title, description,
    content_text, content_json, file_path, file_name, file_size_bytes, mime_type,
    sort_order, created_by, updated_by
)
VALUES (
    sqlc.arg(target_type), sqlc.arg(target_id), sqlc.arg(doc_type), sqlc.arg(title), sqlc.arg(description),
    sqlc.narg(content_text), sqlc.narg(content_json), sqlc.narg(file_path), sqlc.narg(file_name),
    sqlc.narg(file_size_bytes), sqlc.narg(mime_type),
    sqlc.arg(sort_order), sqlc.narg(created_by), sqlc.narg(updated_by)
)
RETURNING id, target_type, target_id, doc_type, title, description,
          content_text, content_json, file_path, file_name, file_size_bytes, mime_type,
          sort_order, created_by, updated_by, created_at, updated_at;

-- name: UpdateDocumentationItem :one
UPDATE documentation_items
SET title = COALESCE(sqlc.narg(title), title),
    description = COALESCE(sqlc.narg(description), description),
    content_text = CASE WHEN sqlc.arg(set_content_text)::bool THEN sqlc.narg(content_text) ELSE content_text END,
    content_json = CASE WHEN sqlc.arg(set_content_json)::bool THEN sqlc.narg(content_json) ELSE content_json END,
    file_path = CASE WHEN sqlc.arg(set_file)::bool THEN sqlc.narg(file_path) ELSE file_path END,
    file_name = CASE WHEN sqlc.arg(set_file)::bool THEN sqlc.narg(file_name) ELSE file_name END,
    file_size_bytes = CASE WHEN sqlc.arg(set_file)::bool THEN sqlc.narg(file_size_bytes) ELSE file_size_bytes END,
    mime_type = CASE WHEN sqlc.arg(set_file)::bool THEN sqlc.narg(mime_type) ELSE mime_type END,
    sort_order = COALESCE(sqlc.narg(sort_order), sort_order),
    updated_by = sqlc.narg(updated_by),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, target_type, target_id, doc_type, title, description,
          content_text, content_json, file_path, file_name, file_size_bytes, mime_type,
          sort_order, created_by, updated_by, created_at, updated_at;

-- name: DeleteDocumentationItem :one
DELETE FROM documentation_items
WHERE id = sqlc.arg(id)
RETURNING id, target_type, target_id, doc_type, title, file_path;
