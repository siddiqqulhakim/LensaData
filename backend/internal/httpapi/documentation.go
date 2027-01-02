package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	sqlcdb "lensadata/backend/internal/db"
)

const (
	maxDocPDFBytes       = 25 << 20 // 25 MiB
	maxDocHackoladeBytes = 20 << 20 // 20 MiB
	maxDocMarkdownBytes  = 2 << 20  // 2 MiB
)

type documentationItemDTO struct {
	ID            string          `json:"id"`
	TargetType    string          `json:"target_type"`
	TargetID      string          `json:"target_id"`
	DocType       string          `json:"doc_type"`
	Title         string          `json:"title"`
	Description   string          `json:"description"`
	ContentText   *string         `json:"content_text,omitempty"`
	ContentJSON   json.RawMessage `json:"content_json,omitempty"`
	FileName      *string         `json:"file_name,omitempty"`
	FileSizeBytes *int64          `json:"file_size_bytes,omitempty"`
	MimeType      *string         `json:"mime_type,omitempty"`
	FileURL       *string         `json:"file_url,omitempty"`
	SortOrder     int             `json:"sort_order"`
	CreatedBy     *string         `json:"created_by,omitempty"`
	CreatedByName *string         `json:"created_by_name,omitempty"`
	UpdatedBy     *string         `json:"updated_by,omitempty"`
	UpdatedByName *string         `json:"updated_by_name,omitempty"`
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     string          `json:"updated_at"`
}

func toDocDTO(
	id pgtype.UUID,
	targetType string,
	targetID pgtype.UUID,
	docType, title, description string,
	contentText pgtype.Text,
	contentJSON []byte,
	filePath, fileName pgtype.Text,
	fileSize pgtype.Int8,
	mimeType pgtype.Text,
	sortOrder int32,
	createdBy, updatedBy pgtype.UUID,
	createdAt, updatedAt pgtype.Timestamptz,
	createdByName, updatedByName string,
) documentationItemDTO {
	idStr := uuid.UUID(id.Bytes).String()
	dto := documentationItemDTO{
		ID:          idStr,
		TargetType:  targetType,
		TargetID:    uuid.UUID(targetID.Bytes).String(),
		DocType:     docType,
		Title:       title,
		Description: description,
		SortOrder:   int(sortOrder),
		CreatedAt:   createdAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:   updatedAt.Time.UTC().Format(time.RFC3339),
	}
	if contentText.Valid {
		v := contentText.String
		dto.ContentText = &v
	}
	if len(contentJSON) > 0 && string(contentJSON) != "null" {
		dto.ContentJSON = json.RawMessage(contentJSON)
	}
	if fileName.Valid && fileName.String != "" {
		v := fileName.String
		dto.FileName = &v
	}
	if fileSize.Valid {
		v := fileSize.Int64
		dto.FileSizeBytes = &v
	}
	if mimeType.Valid && mimeType.String != "" {
		v := mimeType.String
		dto.MimeType = &v
	}
	if filePath.Valid && filePath.String != "" {
		u := "/api/v1/documentation/" + idStr + "/file"
		dto.FileURL = &u
	}
	if createdBy.Valid {
		v := uuid.UUID(createdBy.Bytes).String()
		dto.CreatedBy = &v
	}
	if createdByName != "" {
		v := createdByName
		dto.CreatedByName = &v
	}
	if updatedBy.Valid {
		v := uuid.UUID(updatedBy.Bytes).String()
		dto.UpdatedBy = &v
	}
	if updatedByName != "" {
		v := updatedByName
		dto.UpdatedByName = &v
	}
	return dto
}

func docPermissionCode(targetType, action string) string {
	if targetType == "data_product" {
		return "marketplace_docs:" + action
	}
	return "asset_docs:" + action
}

// hasDocPermission checks granular Apache-style permissions (asset_docs:* / marketplace_docs:*)
// scoped to domainID (or globally / any domain when a data product has no domain_id).
func hasDocPermission(user *auth.DBUser, targetType, action string, domainID *uuid.UUID) bool {
	code := docPermissionCode(targetType, action)
	if authz.Can(user.Subject, code, domainID) {
		return true
	}
	// When a data product is not mapped to a specific domain (domainID == nil), allow
	// domain-scoped roles that hold the granular permission in at least one domain.
	if targetType == "data_product" && domainID == nil {
		for _, b := range user.Subject.Bindings {
			for _, p := range user.Subject.RolePermissions[b.Role] {
				if p == code {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) resolveAssetForDocs(ctx context.Context, assetID uuid.UUID) (sqlcdb.GetCatalogAssetRow, *uuid.UUID, int, string) {
	asset, err := s.pool.Queries.GetCatalogAsset(ctx, pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlcdb.GetCatalogAssetRow{}, nil, http.StatusNotFound, "Asset not found"
		}
		return sqlcdb.GetCatalogAssetRow{}, nil, http.StatusInternalServerError, "Failed to load asset"
	}
	var domID *uuid.UUID
	if asset.DomainID.Valid {
		d := uuid.UUID(asset.DomainID.Bytes)
		domID = &d
	}
	return asset, domID, 0, ""
}

func (s *Server) resolveDocTargetPermission(ctx context.Context, user *auth.DBUser, targetType string, targetID uuid.UUID, action string) (bool, int, string) {
	switch targetType {
	case "asset":
		_, domID, status, msg := s.resolveAssetForDocs(ctx, targetID)
		if status != 0 {
			return false, status, msg
		}
		if !hasDocPermission(user, "asset", action, domID) {
			return false, http.StatusForbidden, "Missing required permission: " + docPermissionCode("asset", action)
		}
		return true, 0, ""
	case "data_product":
		var domID pgtype.UUID
		var visibility, state string
		var deletedAt pgtype.Timestamptz
		err := s.pool.QueryRow(ctx, `SELECT domain_id, visibility, state, deleted_in_source_at FROM data_products WHERE id = $1`, targetID).
			Scan(&domID, &visibility, &state, &deletedAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, http.StatusNotFound, "Data product not found"
			}
			return false, http.StatusInternalServerError, "Failed to load data product"
		}
		var dptr *uuid.UUID
		if domID.Valid {
			d := uuid.UUID(domID.Bytes)
			dptr = &d
		}
		if action == "read" {
			ms := s.marketplaceScopeFor(user)
			canSeeProduct := ms.canRead
			if canSeeProduct {
				isPublished := strings.EqualFold(state, "PUBLISHED")
				isStale := deletedAt.Valid
				hasDomain := false
				if domID.Valid {
					for _, id := range ms.domainIDs {
						if id.Bytes == domID.Bytes {
							hasDomain = true
							break
						}
					}
				}
				if isStale || !isPublished {
					canSeeProduct = ms.hasCatalogRead && (ms.allowAll || hasDomain)
				} else if visibility == "restricted" {
					canSeeProduct = ms.allowAll || hasDomain
				}
			}
			if !canSeeProduct || !hasDocPermission(user, "data_product", "read", dptr) {
				return false, http.StatusForbidden, "Missing required permission: marketplace_docs:read"
			}
			return true, 0, ""
		}
		if !hasDocPermission(user, "data_product", action, dptr) {
			return false, http.StatusForbidden, "Missing required permission: " + docPermissionCode("data_product", action)
		}
		return true, 0, ""
	default:
		return false, http.StatusBadRequest, "Unsupported target type"
	}
}

func (s *Server) docsUploadDir() (string, error) {
	if strings.TrimSpace(s.cfg.UploadsDir) == "" {
		return "", errors.New("upload storage directory is not configured")
	}
	dir := filepath.Join(s.cfg.UploadsDir, "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create docs upload dir: %w", err)
	}
	return dir, nil
}

func sanitizeDocFilename(raw string, fallback string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	base = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == '/' {
			return '_'
		}
		return r
	}, base)
	if base == "" || base == "." || base == ".." {
		return fallback
	}
	return base
}

func (s *Server) savePDFFile(data []byte) (string, error) {
	if len(data) < 5 || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return "", errors.New("file is not a valid PDF document (missing %PDF- header)")
	}
	dir, err := s.docsUploadDir()
	if err != nil {
		return "", err
	}
	name := uuid.NewString() + ".pdf"
	fullPath := filepath.Join(dir, name)
	if err := os.WriteFile(fullPath, data, 0o640); err != nil {
		return "", fmt.Errorf("write pdf: %w", err)
	}
	return fullPath, nil
}

func (s *Server) removeDocFileIfSafe(p string) {
	p = strings.TrimSpace(p)
	if p == "" || strings.TrimSpace(s.cfg.UploadsDir) == "" {
		return
	}
	docsRoot := filepath.Clean(filepath.Join(s.cfg.UploadsDir, "docs"))
	clean := filepath.Clean(p)
	if strings.HasPrefix(clean, docsRoot+string(os.PathSeparator)) {
		_ = os.Remove(clean)
	}
}

// --- Catalog Asset Documentation ---

func (s *Server) handleListAssetDocumentation(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	if allowed, status, msg := s.resolveDocTargetPermission(r.Context(), user, "asset", assetID, "read"); !allowed {
		WriteError(w, r, status, statusCodeName(status), msg)
		return
	}
	s.writeDocumentationList(w, r, "asset", assetID)
}

func (s *Server) handleCreateAssetDocumentation(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	if allowed, status, msg := s.resolveDocTargetPermission(r.Context(), user, "asset", assetID, "write"); !allowed {
		WriteError(w, r, status, statusCodeName(status), msg)
		return
	}
	s.handleCreateDocumentationForTarget(w, r, user, "asset", assetID)
}

// --- Marketplace Data Product Documentation ---

func (s *Server) handleListMarketplaceDocumentation(w http.ResponseWriter, r *http.Request) {
	prod, ok := s.resolveAccessibleProduct(w, r)
	if !ok {
		return
	}
	s.writeDocumentationList(w, r, "data_product", uuid.UUID(prod.ID.Bytes))
}

func (s *Server) handleCreateMarketplaceDocumentation(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	prod, ok := s.resolveAccessibleProduct(w, r)
	if !ok {
		return
	}
	prodID := uuid.UUID(prod.ID.Bytes)
	if allowed, status, msg := s.resolveDocTargetPermission(r.Context(), user, "data_product", prodID, "write"); !allowed {
		WriteError(w, r, status, statusCodeName(status), msg)
		return
	}
	s.handleCreateDocumentationForTarget(w, r, user, "data_product", prodID)
}

func (s *Server) writeDocumentationList(w http.ResponseWriter, r *http.Request, targetType string, targetID uuid.UUID) {
	rows, err := s.pool.Queries.ListDocumentationItemsByTarget(r.Context(), sqlcdb.ListDocumentationItemsByTargetParams{
		TargetType: targetType,
		TargetID:   pgUUID(targetID),
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list documentation items")
		return
	}
	items := make([]documentationItemDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, toDocDTO(
			row.ID, row.TargetType, row.TargetID, row.DocType, row.Title, row.Description,
			row.ContentText, row.ContentJson, row.FilePath, row.FileName, row.FileSizeBytes, row.MimeType,
			row.SortOrder, row.CreatedBy, row.UpdatedBy, row.CreatedAt, row.UpdatedAt,
			row.CreatedByName, row.UpdatedByName,
		))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

type createDocJSONReq struct {
	DocType     string `json:"doc_type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	ContentText string `json:"content_text"`
	SortOrder   int    `json:"sort_order"`
}

func (s *Server) handleCreateDocumentationForTarget(w http.ResponseWriter, r *http.Request, user *auth.DBUser, targetType string, targetID uuid.UUID) {
	ctx := r.Context()
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	var (
		docType     string
		title       string
		description string
		sortOrder   int32
		contentText pgtype.Text
		contentJSON []byte
		filePath    pgtype.Text
		fileName    pgtype.Text
		fileSize    pgtype.Int8
		mimeType    pgtype.Text
	)

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxDocPDFBytes+2<<20)
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "Uploaded file exceeds 25 MiB limit")
				return
			}
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid multipart form")
			return
		}
		defer func() { _ = r.MultipartForm.RemoveAll() }()

		docType = strings.ToLower(strings.TrimSpace(r.FormValue("doc_type")))
		title = strings.TrimSpace(r.FormValue("title"))
		description = strings.TrimSpace(r.FormValue("description"))
		if rawSort := strings.TrimSpace(r.FormValue("sort_order")); rawSort != "" {
			if n, err := strconv.ParseInt(rawSort, 10, 32); err == nil {
				sortOrder = int32(n)
			}
		}

		switch docType {
		case "markdown":
			body := r.FormValue("content_text")
			if len(body) > maxDocMarkdownBytes {
				WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "Markdown content exceeds 2 MiB limit")
				return
			}
			contentText = pgtype.Text{String: body, Valid: true}

		case "pdf":
			f, hdr, err := r.FormFile("file")
			if err != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "PDF file is required", ErrorDetail{Path: "/file", Message: "required"})
				return
			}
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, maxDocPDFBytes+1))
			if err != nil {
				WriteError(w, r, http.StatusBadRequest, "invalid_request", "Failed to read PDF file")
				return
			}
			if len(data) > maxDocPDFBytes {
				WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "PDF file exceeds 25 MiB limit")
				return
			}
			savedPath, err := s.savePDFFile(data)
			if err != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/file", Message: err.Error()})
				return
			}
			safeName := sanitizeDocFilename(hdr.Filename, "document.pdf")
			if title == "" {
				title = strings.TrimSuffix(safeName, filepath.Ext(safeName))
			}
			filePath = pgtype.Text{String: savedPath, Valid: true}
			fileName = pgtype.Text{String: safeName, Valid: true}
			fileSize = pgtype.Int8{Int64: int64(len(data)), Valid: true}
			mimeType = pgtype.Text{String: "application/pdf", Valid: true}

		case "hackolade_erd":
			f, hdr, err := r.FormFile("file")
			if err != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Hackolade .hck.json file is required", ErrorDetail{Path: "/file", Message: "required"})
				return
			}
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, maxDocHackoladeBytes+1))
			if err != nil {
				WriteError(w, r, http.StatusBadRequest, "invalid_request", "Failed to read Hackolade file")
				return
			}
			if len(data) > maxDocHackoladeBytes {
				WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "Hackolade file exceeds 20 MiB limit")
				return
			}
			model, err := ParseHackoladeJSON(data)
			if err != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/file", Message: err.Error()})
				return
			}
			encoded, err := json.Marshal(model)
			if err != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to serialize ER model")
				return
			}
			safeName := sanitizeDocFilename(hdr.Filename, "model.hck.json")
			if title == "" {
				title = model.ModelName
			}
			if description == "" && model.Description != "" {
				description = model.Description
			}
			contentJSON = encoded
			fileName = pgtype.Text{String: safeName, Valid: true}
			fileSize = pgtype.Int8{Int64: int64(len(data)), Valid: true}
			mimeType = pgtype.Text{String: "application/json", Valid: true}

		default:
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unsupported doc_type (must be markdown, pdf, or hackolade_erd)", ErrorDetail{Path: "/doc_type", Message: "invalid"})
			return
		}
	} else {
		var req createDocJSONReq
		if err := json.NewDecoder(io.LimitReader(r.Body, maxDocMarkdownBytes+64*1024)).Decode(&req); err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
			return
		}
		docType = strings.ToLower(strings.TrimSpace(req.DocType))
		if docType == "" {
			docType = "markdown"
		}
		if docType != "markdown" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "File-based doc_type requires multipart/form-data upload")
			return
		}
		title = strings.TrimSpace(req.Title)
		description = strings.TrimSpace(req.Description)
		sortOrder = int32(req.SortOrder)
		contentText = pgtype.Text{String: req.ContentText, Valid: true}
	}

	if title == "" {
		if filePath.Valid {
			s.removeDocFileIfSafe(filePath.String)
		}
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "title is required", ErrorDetail{Path: "/title", Message: "required"})
		return
	}

	created, err := s.pool.Queries.CreateDocumentationItem(ctx, sqlcdb.CreateDocumentationItemParams{
		TargetType:    targetType,
		TargetID:      pgUUID(targetID),
		DocType:       docType,
		Title:         title,
		Description:   description,
		ContentText:   contentText,
		ContentJson:   contentJSON,
		FilePath:      filePath,
		FileName:      fileName,
		FileSizeBytes: fileSize,
		MimeType:      mimeType,
		SortOrder:     sortOrder,
		CreatedBy:     pgUUID(user.ID),
		UpdatedBy:     pgUUID(user.ID),
	})
	if err != nil {
		if filePath.Valid {
			s.removeDocFileIfSafe(filePath.String)
		}
		s.logger.Error("doc_create_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to save documentation item")
		return
	}

	docIDStr := uuid.UUID(created.ID.Bytes).String()
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "documentation.created",
		ResourceType: "documentation_item",
		ResourceID:   docIDStr,
		After: map[string]any{
			"target_type": targetType,
			"target_id":   targetID.String(),
			"doc_type":    docType,
			"title":       title,
		},
		Metadata: map[string]any{
			"target_type": targetType,
			"target_id":   targetID.String(),
			"doc_type":    docType,
			"title":       title,
		},
	})

	WriteJSON(w, http.StatusCreated, toDocDTO(
		created.ID, created.TargetType, created.TargetID, created.DocType, created.Title, created.Description,
		created.ContentText, created.ContentJson, created.FilePath, created.FileName, created.FileSizeBytes, created.MimeType,
		created.SortOrder, created.CreatedBy, created.UpdatedBy, created.CreatedAt, created.UpdatedAt,
		user.DisplayName, user.DisplayName,
	))
}

// --- Item-level Documentation Endpoints ---

func (s *Server) handleGetDocumentationItem(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	docID, err := uuid.Parse(chi.URLParam(r, "doc_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid documentation id")
		return
	}
	row, err := s.pool.Queries.GetDocumentationItemByID(r.Context(), pgUUID(docID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Documentation item not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load documentation item")
		return
	}
	if allowed, status, msg := s.resolveDocTargetPermission(r.Context(), user, row.TargetType, uuid.UUID(row.TargetID.Bytes), "read"); !allowed {
		WriteError(w, r, status, statusCodeName(status), msg)
		return
	}
	WriteJSON(w, http.StatusOK, toDocDTO(
		row.ID, row.TargetType, row.TargetID, row.DocType, row.Title, row.Description,
		row.ContentText, row.ContentJson, row.FilePath, row.FileName, row.FileSizeBytes, row.MimeType,
		row.SortOrder, row.CreatedBy, row.UpdatedBy, row.CreatedAt, row.UpdatedAt,
		row.CreatedByName, row.UpdatedByName,
	))
}

type patchDocJSONReq struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	ContentText *string `json:"content_text"`
	SortOrder   *int    `json:"sort_order"`
}

func (s *Server) handlePatchDocumentationItem(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	docID, err := uuid.Parse(chi.URLParam(r, "doc_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid documentation id")
		return
	}
	ctx := r.Context()
	existing, err := s.pool.Queries.GetDocumentationItemByID(ctx, pgUUID(docID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Documentation item not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load documentation item")
		return
	}
	if allowed, status, msg := s.resolveDocTargetPermission(ctx, user, existing.TargetType, uuid.UUID(existing.TargetID.Bytes), "write"); !allowed {
		WriteError(w, r, status, statusCodeName(status), msg)
		return
	}

	params := sqlcdb.UpdateDocumentationItemParams{
		ID:        pgUUID(docID),
		UpdatedBy: pgUUID(user.ID),
	}
	var newSavedPDFPath string
	oldFilePath := existing.FilePath.String

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxDocPDFBytes+2<<20)
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid multipart form")
			return
		}
		defer func() { _ = r.MultipartForm.RemoveAll() }()

		if v := strings.TrimSpace(r.FormValue("title")); v != "" {
			params.Title = pgtype.Text{String: v, Valid: true}
		}
		if _, ok := r.MultipartForm.Value["description"]; ok {
			params.Description = pgtype.Text{String: strings.TrimSpace(r.FormValue("description")), Valid: true}
		}
		if _, ok := r.MultipartForm.Value["content_text"]; ok {
			params.SetContentText = true
			params.ContentText = pgtype.Text{String: r.FormValue("content_text"), Valid: true}
		}
		if rawSort := strings.TrimSpace(r.FormValue("sort_order")); rawSort != "" {
			if n, err := strconv.ParseInt(rawSort, 10, 32); err == nil {
				params.SortOrder = pgtype.Int4{Int32: int32(n), Valid: true}
			}
		}

		if f, hdr, ferr := r.FormFile("file"); ferr == nil {
			defer f.Close()
			switch existing.DocType {
			case "pdf":
				data, err := io.ReadAll(io.LimitReader(f, maxDocPDFBytes+1))
				if err != nil || len(data) > maxDocPDFBytes {
					WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "PDF file exceeds 25 MiB limit")
					return
				}
				savedPath, err := s.savePDFFile(data)
				if err != nil {
					WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
					return
				}
				newSavedPDFPath = savedPath
				params.SetFile = true
				params.FilePath = pgtype.Text{String: savedPath, Valid: true}
				params.FileName = pgtype.Text{String: sanitizeDocFilename(hdr.Filename, "document.pdf"), Valid: true}
				params.FileSizeBytes = pgtype.Int8{Int64: int64(len(data)), Valid: true}
				params.MimeType = pgtype.Text{String: "application/pdf", Valid: true}
			case "hackolade_erd":
				data, err := io.ReadAll(io.LimitReader(f, maxDocHackoladeBytes+1))
				if err != nil || len(data) > maxDocHackoladeBytes {
					WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "Hackolade file exceeds 20 MiB limit")
					return
				}
				model, err := ParseHackoladeJSON(data)
				if err != nil {
					WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
					return
				}
				encoded, _ := json.Marshal(model)
				params.SetContentJson = true
				params.ContentJson = encoded
				params.SetFile = true
				params.FileName = pgtype.Text{String: sanitizeDocFilename(hdr.Filename, "model.hck.json"), Valid: true}
				params.FileSizeBytes = pgtype.Int8{Int64: int64(len(data)), Valid: true}
				params.MimeType = pgtype.Text{String: "application/json", Valid: true}
			}
		}
	} else {
		var req patchDocJSONReq
		if err := json.NewDecoder(io.LimitReader(r.Body, maxDocMarkdownBytes+64*1024)).Decode(&req); err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
			return
		}
		if req.Title != nil {
			t := strings.TrimSpace(*req.Title)
			if t == "" {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "title cannot be empty")
				return
			}
			params.Title = pgtype.Text{String: t, Valid: true}
		}
		if req.Description != nil {
			params.Description = pgtype.Text{String: strings.TrimSpace(*req.Description), Valid: true}
		}
		if req.ContentText != nil {
			params.SetContentText = true
			params.ContentText = pgtype.Text{String: *req.ContentText, Valid: true}
		}
		if req.SortOrder != nil {
			params.SortOrder = pgtype.Int4{Int32: int32(*req.SortOrder), Valid: true}
		}
	}

	updated, err := s.pool.Queries.UpdateDocumentationItem(ctx, params)
	if err != nil {
		if newSavedPDFPath != "" {
			s.removeDocFileIfSafe(newSavedPDFPath)
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update documentation item")
		return
	}
	if newSavedPDFPath != "" && oldFilePath != "" && oldFilePath != newSavedPDFPath {
		s.removeDocFileIfSafe(oldFilePath)
	}

	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "documentation.updated",
		ResourceType: "documentation_item",
		ResourceID:   docID.String(),
		After: map[string]any{
			"target_type": updated.TargetType,
			"target_id":   uuid.UUID(updated.TargetID.Bytes).String(),
			"doc_type":    updated.DocType,
			"title":       updated.Title,
		},
		Metadata: map[string]any{
			"target_type": updated.TargetType,
			"target_id":   uuid.UUID(updated.TargetID.Bytes).String(),
			"doc_type":    updated.DocType,
			"title":       updated.Title,
		},
	})

	WriteJSON(w, http.StatusOK, toDocDTO(
		updated.ID, updated.TargetType, updated.TargetID, updated.DocType, updated.Title, updated.Description,
		updated.ContentText, updated.ContentJson, updated.FilePath, updated.FileName, updated.FileSizeBytes, updated.MimeType,
		updated.SortOrder, updated.CreatedBy, updated.UpdatedBy, updated.CreatedAt, updated.UpdatedAt,
		existing.CreatedByName, user.DisplayName,
	))
}

func (s *Server) handleDeleteDocumentationItem(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	docID, err := uuid.Parse(chi.URLParam(r, "doc_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid documentation id")
		return
	}
	ctx := r.Context()
	existing, err := s.pool.Queries.GetDocumentationItemByID(ctx, pgUUID(docID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Documentation item not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load documentation item")
		return
	}
	if allowed, status, msg := s.resolveDocTargetPermission(ctx, user, existing.TargetType, uuid.UUID(existing.TargetID.Bytes), "delete"); !allowed {
		WriteError(w, r, status, statusCodeName(status), msg)
		return
	}

	deleted, err := s.pool.Queries.DeleteDocumentationItem(ctx, pgUUID(docID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete documentation item")
		return
	}
	if deleted.FilePath.Valid {
		s.removeDocFileIfSafe(deleted.FilePath.String)
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "documentation.deleted",
		ResourceType: "documentation_item",
		ResourceID:   docID.String(),
		Before: map[string]any{
			"target_type": deleted.TargetType,
			"target_id":   uuid.UUID(deleted.TargetID.Bytes).String(),
			"doc_type":    deleted.DocType,
			"title":       deleted.Title,
		},
		Metadata: map[string]any{
			"target_type": deleted.TargetType,
			"target_id":   uuid.UUID(deleted.TargetID.Bytes).String(),
			"doc_type":    deleted.DocType,
			"title":       deleted.Title,
		},
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleServeDocumentationFile(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	docID, err := uuid.Parse(chi.URLParam(r, "doc_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid documentation id")
		return
	}
	row, err := s.pool.Queries.GetDocumentationItemByID(r.Context(), pgUUID(docID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Documentation item not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load documentation item")
		return
	}
	if allowed, status, msg := s.resolveDocTargetPermission(r.Context(), user, row.TargetType, uuid.UUID(row.TargetID.Bytes), "read"); !allowed {
		WriteError(w, r, status, statusCodeName(status), msg)
		return
	}
	if !row.FilePath.Valid || strings.TrimSpace(row.FilePath.String) == "" {
		WriteError(w, r, http.StatusNotFound, "not_found", "This documentation item has no attached binary file")
		return
	}

	docsRoot := filepath.Clean(filepath.Join(s.cfg.UploadsDir, "docs"))
	clean := filepath.Clean(row.FilePath.String)
	if !strings.HasPrefix(clean, docsRoot+string(os.PathSeparator)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Invalid file path")
		return
	}

	f, err := os.Open(clean)
	if err != nil {
		WriteError(w, r, http.StatusNotFound, "not_found", "Attached file not found on storage")
		return
	}
	defer f.Close()

	mime := "application/pdf"
	if row.MimeType.Valid && row.MimeType.String != "" {
		mime = row.MimeType.String
	}
	fname := sanitizeDocFilename(row.FileName.String, "document.pdf")
	disposition := "inline"
	if strings.EqualFold(r.URL.Query().Get("download"), "1") || strings.EqualFold(r.URL.Query().Get("download"), "true") {
		disposition = "attachment"
	}

	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'none'; object-src 'none'; frame-ancestors 'self'")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, fname))
	w.Header().Set("Cache-Control", "private, max-age=60")
	_, _ = io.Copy(w, f)
}

func statusCodeName(code int) string {
	switch code {
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusUnauthorized:
		return "unauthenticated"
	case http.StatusBadRequest:
		return "invalid_request"
	default:
		return "internal_error"
	}
}
