package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
	"lensadata/backend/internal/secrets"
)

var serviceNameRegex = regexp.MustCompile(`^[a-z0-9_$-]+$`)

var allowedServicePlatforms = map[string]bool{
	"snowflake": true, "dbt": true, "postgres": true, "bigquery": true, "duckdb": true, "spark": true,
}

// credentialKeys are the plaintext credential fields accepted in request
// bodies and encrypted into services.secrets_enc. They are never persisted in
// connection_config and never returned by the API.
var credentialKeys = []string{"password", "private_key", "private_key_passphrase"}

type serviceDTO struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	DisplayName       string          `json:"display_name"`
	Platform          string          `json:"platform"`
	Description       string          `json:"description"`
	TargetServiceID   *string         `json:"target_service_id"`
	TargetServiceName *string         `json:"target_service_name"`
	ConnectionConfig  json.RawMessage `json:"connection_config"`
	IsEnabled         bool            `json:"is_enabled"`
	LastTestedAt      *string         `json:"last_tested_at"`
	LastTestStatus    *string         `json:"last_test_status"`
	LastTestMessage   *string         `json:"last_test_message"`
	LastTestResult    json.RawMessage `json:"last_test_result,omitempty"`
	LastRunAt         *string         `json:"last_run_at"`
	LastRunStatus     *string         `json:"last_run_status"`
	AssetCount        int             `json:"asset_count"`
	CredentialsSet    map[string]bool `json:"credentials_configured,omitempty"`
	CreatedAt         string          `json:"created_at"`
	UpdatedAt         string          `json:"updated_at"`
}

type serviceCreateReq struct {
	Name             string            `json:"name"`
	DisplayName      string            `json:"display_name"`
	Platform         string            `json:"platform"`
	Description      string            `json:"description"`
	TargetServiceID  *string           `json:"target_service_id"`
	ConnectionConfig json.RawMessage   `json:"connection_config"`
	IsEnabled        *bool             `json:"is_enabled"`
	Credentials      map[string]string `json:"credentials"`
}

type servicePatchReq struct {
	DisplayName      *string           `json:"display_name"`
	Platform         *string           `json:"platform"`
	Description      *string           `json:"description"`
	TargetServiceID  *string           `json:"target_service_id"`
	ConnectionConfig json.RawMessage   `json:"connection_config"`
	IsEnabled        *bool             `json:"is_enabled"`
	ClearTarget      bool              `json:"clear_target_service_id"`
	Credentials      map[string]string `json:"credentials"`
}

type serviceTestResponse struct {
	OK           bool             `json:"ok"`
	Message      string           `json:"message"`
	Capabilities map[string]any   `json:"capabilities"`
	Logs         []map[string]any `json:"logs,omitempty"`
}

type serviceRunResponse struct {
	RunID  string `json:"run_id"`
	JobID  int64  `json:"job_id"`
	Status string `json:"status"`
}

type serviceRunRequest struct {
	Resume bool `json:"resume"`
}

func (s *Server) requireIngestionRun(w http.ResponseWriter, r *http.Request) (*auth.DBUser, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, false
	}
	if !authz.Can(user.Subject, "ingestion:run", nil) && !authz.Can(user.Subject, "admin:manage", nil) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: ingestion:run")
		return nil, false
	}
	return user, true
}

func (s *Server) requireMetadataRead(w http.ResponseWriter, r *http.Request) (*auth.DBUser, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, false
	}
	if !authz.Can(user.Subject, "metadata:read", nil) && !authz.Can(user.Subject, "ingestion:run", nil) && !authz.Can(user.Subject, "admin:manage", nil) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: metadata:read")
		return nil, false
	}
	return user, true
}

func parseConnectionConfig(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return map[string]any{}, nil
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, errors.New("connection_config must be a JSON object")
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return cfg, nil
}

func validateSnowflakeConfig(cfg map[string]any) string {
	str := func(k string) string {
		if v, ok := cfg[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	if str("account") == "" {
		return "connection_config.account is required for snowflake services"
	}
	if str("username") == "" {
		return "connection_config.username is required for snowflake services"
	}
	authType := strings.ToLower(str("auth_type"))
	if authType != "password" && authType != "key_pair" {
		return "connection_config.auth_type must be 'password' or 'key_pair'"
	}
	return ""
}

// sanitizeServiceConfig strips secret-ish fields so they never land in
// connection_config (credentials live encrypted in services.secrets_enc).
func sanitizeServiceConfig(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		switch k {
		case "password", "private_key", "private_key_passphrase", "passphrase",
			"password_env", "private_key_env", "private_key_path_env", "private_key_passphrase_env":
			continue
		}
		out[k] = v
	}
	return out
}

// extractCredentials returns the non-empty credential entries from the request.
func extractCredentials(raw map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range credentialKeys {
		if v := strings.TrimSpace(raw[k]); v != "" {
			out[k] = v
		}
	}
	return out
}

// validateCredentialsForAuth enforces required credentials for the auth type.
// `existing` are the decrypted stored credentials (for PATCH when not re-entered).
func validateCredentialsForAuth(cfg map[string]any, creds, existing map[string]string) string {
	authType := strings.ToLower(strings.TrimSpace(asString(cfg["auth_type"])))
	pw := creds["password"]
	if authType == "password" && pw == "" {
		pw = existing["password"]
	}
	if authType == "password" && pw == "" {
		return "credentials.password is required for password auth"
	}
	if authType == "key_pair" {
		key := creds["private_key"]
		if key == "" {
			key = existing["private_key"]
		}
		if key == "" {
			return "credentials.private_key is required for key_pair auth"
		}
	}
	return ""
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func (s *Server) credentialsConfigured(blob []byte) map[string]bool {
	out := map[string]bool{"password": false, "private_key": false, "private_key_passphrase": false}
	for k, v := range s.decryptServiceCredentials(blob) {
		if strings.TrimSpace(v) != "" {
			out[k] = true
		}
	}
	return out
}

// decryptServiceCredentials decrypts services.secrets_enc for worker calls.
func (s *Server) decryptServiceCredentials(blob []byte) map[string]string {
	creds, err := secrets.Decrypt(secrets.DeriveKey(s.cfg.SessionSecret), blob)
	if err != nil {
		return map[string]string{}
	}
	return creds
}

// workerConfig merges connection_config with decrypted credentials for the
// ingestion worker (plaintext is passed over the internal network only).
func (s *Server) workerConfig(cfg map[string]any, credBlob []byte) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		out[k] = v
	}
	for k, v := range s.decryptServiceCredentials(credBlob) {
		out[k] = v
	}
	return out
}

func (s *Server) serviceDTOFromRow(row sqlcdb.GetServiceByIDRow) serviceDTO {
	dto := serviceDTO{
		ID:               uuidString(row.ID),
		Name:             row.Name,
		DisplayName:      row.DisplayName,
		Platform:         row.Platform,
		Description:      row.Description,
		ConnectionConfig: rawOrEmptyObject(row.ConnectionConfig),
		IsEnabled:        row.IsEnabled,
		LastTestedAt:     nullableTime(row.LastTestedAt),
		LastTestStatus:   nullableText(row.LastTestStatus),
		LastTestMessage:  nullableText(row.LastTestMessage),
		LastTestResult:   rawOrNullJSON(row.LastTestResult),
		LastRunAt:        nullableTime(row.LastRunAt),
		LastRunStatus:    nullableText(row.LastRunStatus),
		AssetCount:       int(row.AssetCount),
		CreatedAt:        row.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:        row.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
	if row.TargetServiceID.Valid {
		id := uuidString(row.TargetServiceID)
		dto.TargetServiceID = &id
	}
	if row.TargetServiceName.Valid {
		n := row.TargetServiceName.String
		dto.TargetServiceName = &n
	}
	return dto
}

func (s *Server) listServiceDTOFromRow(row sqlcdb.ListServicesRow) serviceDTO {
	dto := serviceDTO{
		ID:               uuidString(row.ID),
		Name:             row.Name,
		DisplayName:      row.DisplayName,
		Platform:         row.Platform,
		Description:      row.Description,
		ConnectionConfig: rawOrEmptyObject(row.ConnectionConfig),
		IsEnabled:        row.IsEnabled,
		LastTestedAt:     nullableTime(row.LastTestedAt),
		LastTestStatus:   nullableText(row.LastTestStatus),
		LastTestMessage:  nullableText(row.LastTestMessage),
		LastTestResult:   rawOrNullJSON(row.LastTestResult),
		LastRunAt:        nullableTime(row.LastRunAt),
		LastRunStatus:    nullableText(row.LastRunStatus),
		AssetCount:       int(row.AssetCount),
		CreatedAt:        row.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:        row.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
	if row.TargetServiceID.Valid {
		id := uuidString(row.TargetServiceID)
		dto.TargetServiceID = &id
	}
	if row.TargetServiceName.Valid {
		n := row.TargetServiceName.String
		dto.TargetServiceName = &n
	}
	return dto
}

func (s *Server) handleListServices(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireMetadataRead(w, r); !ok {
		return
	}
	q := r.URL.Query()
	lim, off := 100, 0
	if v := q.Get("limit"); v != "" {
		if n, err := atoi(v); err == nil && n >= 1 {
			lim = min(n, 200)
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := atoi(v); err == nil && n >= 0 {
			off = n
		}
	}
	rows, err := s.pool.Queries.ListServices(r.Context(), sqlcdb.ListServicesParams{
		Platform: textOrNull(strings.ToLower(strings.TrimSpace(q.Get("platform")))),
		Q:        textOrNull(strings.TrimSpace(q.Get("q"))),
		Lim:      int32(lim), Off: int32(off),
	})
	if err != nil {
		s.logger.Error("services_list_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list services")
		return
	}
	items := make([]serviceDTO, 0, len(rows))
	total := 0
	for _, row := range rows {
		items = append(items, s.listServiceDTOFromRow(row))
		if int(row.Total) > total {
			total = int(row.Total)
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{"services": items, "total": total, "limit": lim, "offset": off})
}

func (s *Server) handleGetService(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireMetadataRead(w, r); !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service id")
		return
	}
	row, qerr := s.pool.Queries.GetServiceByID(r.Context(), pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
		return
	}
	dto := s.serviceDTOFromRow(row)
	dto.CredentialsSet = s.credentialsConfigured(s.loadSecrets(r.Context(), pgUUID(id)))
	WriteJSON(w, http.StatusOK, dto)
}

// loadSecrets returns the raw encrypted blob for a service (nil when absent).
func (s *Server) loadSecrets(ctx context.Context, id pgtype.UUID) []byte {
	blob, err := s.pool.Queries.GetServiceSecretsByID(ctx, id)
	if err != nil {
		return nil
	}
	return blob
}

func (s *Server) handleCreateService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireIngestionRun(w, r)
	if !ok {
		return
	}
	var req serviceCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if name == "" || !serviceNameRegex.MatchString(name) {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name must match ^[a-z0-9_$-]+$", ErrorDetail{Path: "/name", Message: "invalid name"})
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = name
	}
	platform := strings.ToLower(strings.TrimSpace(req.Platform))
	if !allowedServicePlatforms[platform] {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "platform must be one of snowflake|dbt|postgres|bigquery|duckdb|spark")
		return
	}
	cfg, cfgErr := parseConnectionConfig(req.ConnectionConfig)
	if cfgErr != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", cfgErr.Error())
		return
	}
	// Accept credentials either in the dedicated `credentials` object or inline
	// in connection_config (legacy form fields); they are never stored in config.
	creds := extractCredentials(req.Credentials)
	for _, k := range credentialKeys {
		if v, ok := cfg[k].(string); ok && strings.TrimSpace(v) != "" {
			if _, set := creds[k]; !set {
				creds[k] = strings.TrimSpace(v)
			}
		}
	}
	cfg = sanitizeServiceConfig(cfg)
	if platform == "snowflake" {
		if msg := validateSnowflakeConfig(cfg); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
		if msg := validateCredentialsForAuth(cfg, creds, nil); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	}
	var secretsEnc []byte
	if platform == "snowflake" && len(creds) > 0 {
		enc, eerr := secrets.Encrypt(secrets.DeriveKey(s.cfg.SessionSecret), creds)
		if eerr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to encrypt credentials")
			return
		}
		secretsEnc = enc
	}
	var targetID pgtype.UUID
	if req.TargetServiceID != nil && strings.TrimSpace(*req.TargetServiceID) != "" {
		tid, perr := uuid.Parse(strings.TrimSpace(*req.TargetServiceID))
		if perr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid target_service_id")
			return
		}
		if _, terr := s.pool.Queries.GetServiceTarget(r.Context(), pgUUID(tid)); terr != nil {
			if errors.Is(terr, pgx.ErrNoRows) {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Target service not found")
				return
			}
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to validate target service")
			return
		}
		if tid == uuid.Nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid target_service_id")
			return
		}
		targetID = pgUUID(tid)
	}
	cfgJSON, _ := json.Marshal(cfg)
	enabled := true
	if req.IsEnabled != nil {
		enabled = *req.IsEnabled
	}
	ctx := r.Context()
	created, err := s.pool.Queries.CreateService(ctx, sqlcdb.CreateServiceParams{
		Name: name, DisplayName: displayName, Platform: platform, Description: strings.TrimSpace(req.Description),
		TargetServiceID: targetID, ConnectionConfig: cfgJSON, IsEnabled: enabled, CreatedBy: pgUUID(user.ID),
		SecretsEnc: secretsEnc,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			WriteError(w, r, http.StatusConflict, "conflict", "A service with this name already exists")
			return
		}
		s.logger.Error("service_create_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create service")
		return
	}
	_, _ = s.pool.Queries.InsertAuditLog(ctx, insertAuditParams(&user.ID, "service.created", "service", uuidString(created), map[string]any{
		"name": name, "platform": platform,
	}))
	row, qerr := s.pool.Queries.GetServiceByID(ctx, created)
	if qerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to reload service")
		return
	}
	dto := s.serviceDTOFromRow(row)
	dto.CredentialsSet = s.credentialsConfigured(secretsEnc)
	WriteJSON(w, http.StatusCreated, dto)
}

func (s *Server) handlePatchService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireIngestionRun(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service id")
		return
	}
	ctx := r.Context()
	cur, qerr := s.pool.Queries.GetServiceByID(ctx, pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
		return
	}
	var req servicePatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	displayName := cur.DisplayName
	if req.DisplayName != nil && strings.TrimSpace(*req.DisplayName) != "" {
		displayName = strings.TrimSpace(*req.DisplayName)
	}
	platform := cur.Platform
	if req.Platform != nil && strings.TrimSpace(*req.Platform) != "" {
		p := strings.ToLower(strings.TrimSpace(*req.Platform))
		if !allowedServicePlatforms[p] {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unsupported platform")
			return
		}
		platform = p
	}
	description := cur.Description
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
	}
	enabled := cur.IsEnabled
	if req.IsEnabled != nil {
		enabled = *req.IsEnabled
	}
	targetID := cur.TargetServiceID
	if req.ClearTarget {
		targetID = pgtype.UUID{}
	}
	if req.TargetServiceID != nil {
		if strings.TrimSpace(*req.TargetServiceID) == "" {
			targetID = pgtype.UUID{}
		} else {
			tid, perr := uuid.Parse(strings.TrimSpace(*req.TargetServiceID))
			if perr != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid target_service_id")
				return
			}
			if tid == id {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "A service cannot target itself")
				return
			}
			if _, terr := s.pool.Queries.GetServiceTarget(ctx, pgUUID(tid)); terr != nil {
				if errors.Is(terr, pgx.ErrNoRows) {
					WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Target service not found")
					return
				}
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to validate target service")
				return
			}
			targetID = pgUUID(tid)
		}
	}
	cfgJSON := cur.ConnectionConfig
	var updatedCfg map[string]any
	_ = json.Unmarshal(cfgJSON, &updatedCfg)
	inlineCreds := map[string]string{}
	if len(bytes.TrimSpace(req.ConnectionConfig)) > 0 && string(bytes.TrimSpace(req.ConnectionConfig)) != "null" {
		cfg, cfgErr := parseConnectionConfig(req.ConnectionConfig)
		if cfgErr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", cfgErr.Error())
			return
		}
		for _, k := range credentialKeys {
			if v, ok := cfg[k].(string); ok && strings.TrimSpace(v) != "" {
				inlineCreds[k] = strings.TrimSpace(v)
			}
		}
		cfg = sanitizeServiceConfig(cfg)
		if platform == "snowflake" {
			if msg := validateSnowflakeConfig(cfg); msg != "" {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
				return
			}
		}
		updatedCfg = cfg
		cfgJSON, _ = json.Marshal(cfg)
	} else if platform == "snowflake" {
		if msg := validateSnowflakeConfig(updatedCfg); msg != "" && cur.Platform != "snowflake" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	}

	// Credentials: merge newly supplied values over stored ones (empty keeps
	// the existing value). Stored encrypted in services.secrets_enc.
	curSecretsBlob := s.loadSecrets(ctx, pgUUID(id))
	newCreds := extractCredentials(req.Credentials)
	for k, v := range inlineCreds {
		if _, set := newCreds[k]; !set {
			newCreds[k] = v
		}
	}
	mergedCreds := s.decryptServiceCredentials(curSecretsBlob)
	for k, v := range newCreds {
		mergedCreds[k] = v
	}
	if platform == "snowflake" && len(mergedCreds) > 0 {
		if msg := validateCredentialsForAuth(updatedCfg, mergedCreds, nil); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	}
	secretsEnc := curSecretsBlob
	if len(newCreds) > 0 && platform == "snowflake" {
		enc, eerr := secrets.Encrypt(secrets.DeriveKey(s.cfg.SessionSecret), mergedCreds)
		if eerr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to encrypt credentials")
			return
		}
		secretsEnc = enc
	}
	if _, uerr := s.pool.Queries.UpdateService(ctx, sqlcdb.UpdateServiceParams{
		DisplayName: displayName, Platform: platform, Description: description,
		TargetServiceID: targetID, ConnectionConfig: cfgJSON, IsEnabled: enabled, ID: pgUUID(id),
		SecretsEnc: secretsEnc,
	}); uerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update service")
		return
	}
	_, _ = s.pool.Queries.InsertAuditLog(ctx, insertAuditParams(&user.ID, "service.updated", "service", uuidString(cur.ID), map[string]any{
		"name": cur.Name,
	}))
	row, _ := s.pool.Queries.GetServiceByID(ctx, pgUUID(id))
	dto := s.serviceDTOFromRow(row)
	dto.CredentialsSet = s.credentialsConfigured(secretsEnc)
	WriteJSON(w, http.StatusOK, dto)
}

func (s *Server) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireIngestionRun(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service id")
		return
	}
	ctx := r.Context()
	dependents, cerr := s.pool.Queries.CountServiceDependents(ctx, pgUUID(id))
	if cerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check service references")
		return
	}
	if dependents > 0 {
		WriteError(w, r, http.StatusConflict, "conflict",
			fmt.Sprintf("Service is still referenced as target_service_id by %d other service(s)", dependents))
		return
	}
	row, gerr := s.pool.Queries.GetServiceByID(ctx, pgUUID(id))
	if gerr != nil {
		if errors.Is(gerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
		return
	}
	deleted, derr := s.pool.Queries.DeleteService(ctx, pgUUID(id))
	if derr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete service")
		return
	}
	if deleted == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
		return
	}
	_, _ = s.pool.Queries.InsertAuditLog(ctx, insertAuditParams(&user.ID, "service.deleted", "service", uuidString(row.ID), map[string]any{
		"name": row.Name, "platform": row.Platform,
	}))
	WriteJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"message": "Service deleted. Catalog assets remain but are no longer linked to this service (service_id = NULL).",
	})
}

func (s *Server) callWorker(ctx context.Context, path string, payload any, timeout time.Duration) (int, []byte, error) {
	body, _ := json.Marshal(payload)
	url := strings.TrimRight(s.cfg.IngestionWorkerURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.IngestionServiceToken)
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, out, nil
}

func (s *Server) handleTestService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireIngestionRun(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service id")
		return
	}
	ctx := r.Context()
	row, qerr := s.pool.Queries.GetServiceByID(ctx, pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
		return
	}
	if row.Platform != "snowflake" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Connection test is only supported for snowflake services")
		return
	}
	var cfg map[string]any
	_ = json.Unmarshal(row.ConnectionConfig, &cfg)
	cfg = s.workerConfig(cfg, s.loadSecrets(ctx, row.ID))
	res := s.runWorkerTest(ctx, cfg, row.Name, uuidString(row.ID))
	testStatus := "error"
	var msgText string
	if res.OK {
		testStatus = "ok"
	} else {
		msgText = res.Message
	}
	if len(msgText) > 1000 {
		msgText = msgText[:1000]
	}
	testResultJSON, _ := json.Marshal(res)
	_, _ = s.pool.Queries.UpdateServiceTestResult(ctx, sqlcdb.UpdateServiceTestResultParams{
		Status: pgtype.Text{String: testStatus, Valid: true}, Message: pgtype.Text{String: msgText, Valid: msgText != ""},
		LastTestResult: testResultJSON, ID: row.ID,
	})
	_, _ = s.pool.Queries.InsertAuditLog(ctx, insertAuditParams(&user.ID, "service.tested", "service", uuidString(row.ID), map[string]any{
		"status": testStatus,
	}))
	WriteJSON(w, http.StatusOK, res)
}

type serviceTestConfigReq struct {
	Name             string            `json:"name"`
	Platform         string            `json:"platform"`
	ConnectionConfig json.RawMessage   `json:"connection_config"`
	Credentials      map[string]string `json:"credentials"`
	// ServiceID is optional: when credentials are left blank on Edit, the stored
	// encrypted credentials for this service are used for the test.
	ServiceID string `json:"service_id"`
}

// handleTestServiceConfig tests a connection using the submitted config without
// persisting anything (no service create/update, no last_test_* update, no audit).
func (s *Server) handleTestServiceConfig(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireIngestionRun(w, r); !ok {
		return
	}
	var req serviceTestConfigReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	platform := strings.ToLower(strings.TrimSpace(req.Platform))
	if platform == "" {
		platform = "snowflake"
	}
	if platform != "snowflake" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Connection test is only supported for snowflake services")
		return
	}
	cfg, cfgErr := parseConnectionConfig(req.ConnectionConfig)
	if cfgErr != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", cfgErr.Error())
		return
	}
	creds := extractCredentials(req.Credentials)
	for _, k := range credentialKeys {
		if v, ok := cfg[k].(string); ok && strings.TrimSpace(v) != "" {
			if _, set := creds[k]; !set {
				creds[k] = strings.TrimSpace(v)
			}
		}
	}
	if len(creds) == 0 && strings.TrimSpace(req.ServiceID) != "" {
		if sid, perr := uuid.Parse(strings.TrimSpace(req.ServiceID)); perr == nil {
			creds = s.decryptServiceCredentials(s.loadSecrets(r.Context(), pgUUID(sid)))
		}
	}
	cfg = sanitizeServiceConfig(cfg)
	if msg := validateSnowflakeConfig(cfg); msg != "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
		return
	}
	if msg := validateCredentialsForAuth(cfg, creds, nil); msg != "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
		return
	}
	// Ephemeral test: credentials are passed in memory to the worker only.
	for k, v := range creds {
		cfg[k] = v
	}
	res := s.runWorkerTest(r.Context(), cfg, strings.TrimSpace(req.Name), "")
	WriteJSON(w, http.StatusOK, res)
}

func (s *Server) runWorkerTest(ctx context.Context, cfg map[string]any, name, serviceID string) serviceTestResponse {
	t0 := time.Now()
	status, respBody, callErr := s.callWorker(ctx, "/internal/test-snowflake", map[string]any{
		"service_id":        serviceID,
		"name":              name,
		"connection_config": cfg,
	}, 60*time.Second)
	res := serviceTestResponse{OK: false, Message: "", Capabilities: map[string]any{}}
	if callErr != nil {
		res.Message = "Worker unreachable: " + callErr.Error()
	} else if status >= 300 {
		res.Message = fmt.Sprintf("Worker returned %d: %s", status, strings.TrimSpace(string(respBody)))
	} else {
		var parsed serviceTestResponse
		if uerr := json.Unmarshal(respBody, &parsed); uerr == nil {
			res = parsed
			if res.Capabilities == nil {
				res.Capabilities = map[string]any{}
			}
		} else {
			res.Message = "Invalid worker response"
		}
	}
	res.Capabilities["duration_ms"] = time.Since(t0).Milliseconds()
	s.mirrorTestLogs(ctx, serviceID, name, res)
	return res
}

// mirrorTestLogs copies test-connection debug entries into the API container log
// at their real level (the worker only sees its own LOG_LEVEL). The same entries
// are already returned to the caller in the /test response for the modal viewer.
func (s *Server) mirrorTestLogs(ctx context.Context, serviceID, name string, res serviceTestResponse) {
	if s.logger == nil {
		return
	}
	for _, entry := range res.Logs {
		lvl, _ := entry["level"].(string)
		msg, _ := entry["message"].(string)
		extraRaw, _ := entry["extra"].(map[string]any)
		args := []any{"service_id", serviceID, "service", name}
		for k, v := range extraRaw {
			args = append(args, k, v)
		}
		switch strings.ToLower(lvl) {
		case "debug":
			s.logger.Debug("snowflake_test_log", append([]any{"event", msg}, args...)...)
		case "warning", "warn":
			s.logger.Warn("snowflake_test_log", append([]any{"event", msg}, args...)...)
		case "error":
			s.logger.Error("snowflake_test_log", append([]any{"event", msg}, args...)...)
		default:
			s.logger.Info("snowflake_test_log", append([]any{"event", msg}, args...)...)
		}
	}
}

func (s *Server) handleRunService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireIngestionRun(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service id")
		return
	}
	ctx := r.Context()
	row, qerr := s.pool.Queries.GetServiceByID(ctx, pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
		return
	}
	if row.Platform != "snowflake" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Run Now is only supported for snowflake services (use Upload Artifacts for dbt)")
		return
	}
	if !row.IsEnabled {
		WriteError(w, r, http.StatusConflict, "conflict", "Service is disabled")
		return
	}
	if s.snowflakeRunEnqueue == nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Job enqueue is not configured")
		return
	}
	var reqBody serviceRunRequest
	_ = json.NewDecoder(r.Body).Decode(&reqBody)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	// Single-flight per service: refuse a second concurrent run while one is queued/running.
	active, aerr := q.HasActiveServiceIngestionRun(ctx, row.ID)
	if aerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check active runs")
		return
	}
	if active {
		WriteError(w, r, http.StatusConflict, "conflict", "An ingestion run is already queued or running for this service")
		return
	}

	// Resume: reuse a failed/partial run of this service and continue from its checkpoint.
	runID := "sf-" + uuid.NewString()
	status := "running"
	fresh := false
	if reqBody.Resume {
		if prev, perr := q.GetResumableServiceRun(ctx, row.ID); perr == nil && strings.TrimSpace(prev.RunID) != "" {
			runID = prev.RunID
			status = "running"
			fresh = true
			if _, rerr := q.RequeueRunForResume(ctx, runID); rerr != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to reset run for resume")
				return
			}
		}
	}
	if !fresh {
		if _, cerr := q.CreateServiceIngestionRun(ctx, sqlcdb.CreateServiceIngestionRunParams{
			SourceType: "snowflake", RunID: runID, Producer: "lensadata-ui", Status: "running",
			ServiceID: row.ID, TriggeredBy: pgUUID(user.ID), Summary: []byte("{}"),
		}); cerr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record ingestion run")
			return
		}
	}
	var cfg map[string]any
	_ = json.Unmarshal(row.ConnectionConfig, &cfg)
	s.attachLineageWatermarks(ctx, row.ID, cfg)
	args := jobs.SnowflakeIngestArgs{
		RunID: runID, ServiceID: uuidString(row.ID), ServiceName: row.Name,
		Config: cfg, SecretsEnc: base64.StdEncoding.EncodeToString(s.loadSecrets(ctx, row.ID)),
		Fresh: fresh,
	}
	jobID, jerr := s.snowflakeRunEnqueue(ctx, tx, args)
	if jerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to enqueue ingestion job")
		return
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "service.run_requested", "service", uuidString(row.ID), map[string]any{
		"run_id": runID, "job_id": jobID, "resume": reqBody.Resume,
	}))
	if cerr := tx.Commit(ctx); cerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusAccepted, serviceRunResponse{RunID: runID, JobID: jobID, Status: status})
}

// attachLineageWatermarks injects the service's persisted query/access history
// watermarks into the worker connection_config so history phases run
// incrementally (only rows newer than the last completed window).
func (s *Server) attachLineageWatermarks(ctx context.Context, serviceID pgtype.UUID, cfg map[string]any) {
	if cfg == nil {
		return
	}
	wm, err := s.pool.Queries.GetServiceLineageWatermarks(ctx, serviceID)
	if err != nil {
		return
	}
	if wm.QueryHistoryWatermark.Valid {
		cfg["query_history_watermark"] = wm.QueryHistoryWatermark.Time.UTC().Format(time.RFC3339)
	}
	if wm.AccessHistoryWatermark.Valid {
		cfg["access_history_watermark"] = wm.AccessHistoryWatermark.Time.UTC().Format(time.RFC3339)
	}
}

func atoi(sv string) (int, error) {
	n := 0
	neg := false
	for i, ch := range sv {
		if i == 0 && ch == '-' {
			neg = true
			continue
		}
		if ch < '0' || ch > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int(ch-'0')
	}
	if neg {
		n = -n
	}
	return n, nil
}

// helper for uploads: resolve service_id -> FQN prefix (target service if any).
func (s *Server) resolveUploadService(ctx context.Context, serviceIDRaw, explicitServiceName, platform string) (pgtype.UUID, string, error) {
	if strings.TrimSpace(serviceIDRaw) != "" {
		sid, err := uuid.Parse(strings.TrimSpace(serviceIDRaw))
		if err != nil {
			return pgtype.UUID{}, "", errors.New("invalid service_id")
		}
		svc, serr := s.pool.Queries.GetServiceTarget(ctx, pgUUID(sid))
		if serr != nil {
			if errors.Is(serr, pgx.ErrNoRows) {
				return pgtype.UUID{}, "", errors.New("service not found")
			}
			return pgtype.UUID{}, "", serr
		}
		name := svc.Name
		if svc.TargetServiceName.Valid {
			name = svc.TargetServiceName.String
		}
		return svc.ID, strings.ToLower(name), nil
	}
	name := strings.ToLower(strings.TrimSpace(explicitServiceName))
	if name == "" && platform == "snowflake" {
		name = "amman_snowflake"
	}
	return pgtype.UUID{}, name, nil
}

// handleServiceRunEnqueue is set in NewServer via Deps.SnowflakeRunEnqueue.

// keep goimports happy for time usage in null helpers
var _ = time.Second
var _ pgtype.UUID

func rawOrNullJSON(b []byte) json.RawMessage {
	if len(bytes.TrimSpace(b)) == 0 || string(bytes.TrimSpace(b)) == "null" {
		return nil
	}
	return json.RawMessage(b)
}
