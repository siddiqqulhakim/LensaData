package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/secrets"
)

var allowedServicePlatforms = map[string]bool{
	"snowflake": true, "dbt": true, "powerbi": true, "postgres": true, "bigquery": true, "duckdb": true, "spark": true,
}

// credentialKeys are the plaintext credential fields accepted in request
// bodies and encrypted into services.secrets_enc. They are never persisted in
// connection_config and never returned by the API.
var credentialKeys = []string{"password", "private_key", "private_key_passphrase", "client_secret"}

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
	LastRunAt           *string         `json:"last_run_at"`
	LastRunStatus       *string         `json:"last_run_status"`
	AssetCount          int             `json:"asset_count"`
	ActiveScheduleCount int             `json:"active_schedule_count"`
	NextScheduledRunAt  *string         `json:"next_scheduled_run_at"`
	CredentialsSet      map[string]bool `json:"credentials_configured,omitempty"`
	CreatedAt           string          `json:"created_at"`
	UpdatedAt           string          `json:"updated_at"`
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

func validatePowerbiConfig(cfg map[string]any, envAvailable bool) string {
	useEnv, _ := cfg["use_env_credentials"].(bool)
	apiMode := strings.ToLower(strings.TrimSpace(asString(cfg["api_mode"])))
	if apiMode != "" && apiMode != "auto" && apiMode != "scanner" && apiMode != "workspace" {
		return "connection_config.api_mode must be 'auto', 'scanner', or 'workspace'"
	}
	if useEnv {
		if !envAvailable {
			return "use_env_credentials is enabled but no Entra ID credentials are configured in server environment (POWERBI_* or OIDC_*)"
		}
		return ""
	}
	if strings.TrimSpace(asString(cfg["tenant_id"])) == "" {
		return "connection_config.tenant_id is required for powerbi services (or enable use_env_credentials)"
	}
	if strings.TrimSpace(asString(cfg["client_id"])) == "" {
		return "connection_config.client_id is required for powerbi services (or enable use_env_credentials)"
	}
	return ""
}

func validatePowerbiCredentials(cfg map[string]any, creds, existing map[string]string, envAvailable bool) string {
	if useEnv, _ := cfg["use_env_credentials"].(bool); useEnv {
		if !envAvailable {
			return "Server Entra ID environment credentials are not configured"
		}
		return ""
	}
	sec := creds["client_secret"]
	if sec == "" {
		sec = existing["client_secret"]
	}
	if sec == "" {
		return "credentials.client_secret is required for powerbi services (or enable use_env_credentials)"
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
			"password_env", "private_key_env", "private_key_path_env", "private_key_passphrase_env",
			"client_secret", "client_secret_env":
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

func (s *Server) deriveSecretsKey() []byte {
	if len(s.secretsKey) > 0 {
		return s.secretsKey
	}
	return secrets.DeriveKey(s.cfg.EffectiveSecretsKey())
}

func (s *Server) credentialsConfigured(blob []byte) map[string]bool {
	out := map[string]bool{
		"password":               false,
		"private_key":            false,
		"private_key_passphrase": false,
		"client_secret":          false,
	}
	for k, v := range s.decryptServiceCredentials(blob) {
		if strings.TrimSpace(v) != "" {
			out[k] = true
		}
	}
	return out
}

func (s *Server) powerbiEnvAvailable() bool {
	if s.cfg == nil {
		return false
	}
	_, _, _, src := s.cfg.EffectivePowerBIEnvCredentials()
	return src != "none"
}

// handlePowerbiEnvDefaults reports whether server-side Entra ID credentials
// (POWERBI_* or OIDC_*) are configured for optional one-click Power BI setup.
// Secrets are never returned.
func (s *Server) handlePowerbiEnvDefaults(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAnyGlobal(w, r, "services:manage", "services:test", "ingestion:run", "admin:manage"); !ok {
		return
	}
	tid, cid, _, src := s.cfg.EffectivePowerBIEnvCredentials()
	WriteJSON(w, http.StatusOK, map[string]any{
		"configured": src != "none",
		"source":     src,
		"tenant_id":  tid,
		"client_id":  cid,
	})
}

// decryptServiceCredentials decrypts services.secrets_enc for worker calls.
// If SECRETS_ENCRYPTION_KEY was recently separated from SESSION_SECRET, falls
// back to SESSION_SECRET so existing encrypted credentials remain readable.
func (s *Server) decryptServiceCredentials(blob []byte) map[string]string {
	creds, err := secrets.Decrypt(s.deriveSecretsKey(), blob)
	if err == nil {
		return creds
	}
	if s.cfg != nil && s.cfg.SecretsEncryptionKey != "" && s.cfg.SessionSecret != "" {
		if fallback, ferr := secrets.Decrypt(secrets.DeriveKey(s.cfg.SessionSecret), blob); ferr == nil {
			return fallback
		}
	}
	return map[string]string{}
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

func buildServiceDTO(
	id pgtype.UUID, name, displayName, platform, description string,
	targetID pgtype.UUID, targetName pgtype.Text,
	connCfg []byte, isEnabled bool,
	lastTestedAt pgtype.Timestamptz, lastTestStatus, lastTestMessage pgtype.Text, lastTestResult []byte,
	lastRunAt pgtype.Timestamptz, lastRunStatus pgtype.Text,
	assetCount, activeScheduleCount int32, nextScheduledRunAt pgtype.Timestamptz,
	createdAt, updatedAt pgtype.Timestamptz,
) serviceDTO {
	return serviceDTO{
		ID:                  uuidString(id),
		Name:                name,
		DisplayName:         displayName,
		Platform:            platform,
		Description:         description,
		TargetServiceID:     uuidPtrFromPg(targetID),
		TargetServiceName:   nullableText(targetName),
		ConnectionConfig:    rawOrEmptyObject(connCfg),
		IsEnabled:           isEnabled,
		LastTestedAt:        nullableTime(lastTestedAt),
		LastTestStatus:      nullableText(lastTestStatus),
		LastTestMessage:     nullableText(lastTestMessage),
		LastTestResult:      rawOrNullJSON(lastTestResult),
		LastRunAt:           nullableTime(lastRunAt),
		LastRunStatus:       nullableText(lastRunStatus),
		AssetCount:          int(assetCount),
		ActiveScheduleCount: int(activeScheduleCount),
		NextScheduledRunAt:  nullableTime(nextScheduledRunAt),
		CreatedAt:           createdAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:           updatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func serviceDTOFromRow(row sqlcdb.GetServiceByIDRow) serviceDTO {
	return buildServiceDTO(
		row.ID, row.Name, row.DisplayName, row.Platform, row.Description,
		row.TargetServiceID, row.TargetServiceName,
		row.ConnectionConfig, row.IsEnabled,
		row.LastTestedAt, row.LastTestStatus, row.LastTestMessage, row.LastTestResult,
		row.LastRunAt, row.LastRunStatus,
		row.AssetCount, row.ActiveScheduleCount, row.NextScheduledRunAt,
		row.CreatedAt, row.UpdatedAt,
	)
}

func listServiceDTOFromRow(row sqlcdb.ListServicesRow) serviceDTO {
	return buildServiceDTO(
		row.ID, row.Name, row.DisplayName, row.Platform, row.Description,
		row.TargetServiceID, row.TargetServiceName,
		row.ConnectionConfig, row.IsEnabled,
		row.LastTestedAt, row.LastTestStatus, row.LastTestMessage, row.LastTestResult,
		row.LastRunAt, row.LastRunStatus,
		row.AssetCount, row.ActiveScheduleCount, row.NextScheduledRunAt,
		row.CreatedAt, row.UpdatedAt,
	)
}

func (s *Server) handleListServices(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireMetadataRead(w, r); !ok {
		return
	}
	q := r.URL.Query()
	lim, off := 100, 0
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			lim = min(n, 200)
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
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
		items = append(items, listServiceDTOFromRow(row))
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
	dto := serviceDTOFromRow(row)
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
	user, ok := s.requireAnyGlobal(w, r, "services:manage", "ingestion:run", "admin:manage")
	if !ok {
		return
	}
	var req serviceCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if name == "" || !serviceNameRe.MatchString(name) {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name must match ^[a-z0-9_$-]+$", ErrorDetail{Path: "/name", Message: "invalid name"})
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = name
	}
	platform := strings.ToLower(strings.TrimSpace(req.Platform))
	if !allowedServicePlatforms[platform] {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "platform must be one of snowflake|dbt|powerbi|postgres|bigquery|duckdb|spark")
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
	if platform == "powerbi" {
		envOK := s.powerbiEnvAvailable()
		if msg := validatePowerbiConfig(cfg, envOK); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
		if msg := validatePowerbiCredentials(cfg, creds, nil, envOK); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	}
	var secretsEnc []byte
	if (platform == "snowflake" || platform == "powerbi") && len(creds) > 0 {
		enc, eerr := secrets.Encrypt(s.deriveSecretsKey(), creds)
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
	_ = RecordAudit(ctx, s.pool.Pool, AuditEntry{
		Actor:        user,
		Action:       "service.created",
		ResourceType: "service",
		ResourceID:   uuidString(created),
		After: map[string]any{
			"name":              name,
			"display_name":      displayName,
			"platform":          platform,
			"description":       strings.TrimSpace(req.Description),
			"is_enabled":        enabled,
			"target_service_id": uuidPtrFromPg(targetID),
			"connection_config": cfg,
		},
		Metadata: map[string]any{"name": name, "platform": platform},
	})
	row, qerr := s.pool.Queries.GetServiceByID(ctx, created)
	if qerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to reload service")
		return
	}
	dto := serviceDTOFromRow(row)
	dto.CredentialsSet = s.credentialsConfigured(secretsEnc)
	WriteJSON(w, http.StatusCreated, dto)
}

func (s *Server) handlePatchService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAnyGlobal(w, r, "services:manage", "ingestion:run", "admin:manage")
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
		if platform == "powerbi" {
			if msg := validatePowerbiConfig(cfg, s.powerbiEnvAvailable()); msg != "" {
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
	} else if platform == "powerbi" {
		if msg := validatePowerbiConfig(updatedCfg, s.powerbiEnvAvailable()); msg != "" && cur.Platform != "powerbi" {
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
	if platform == "powerbi" {
		if msg := validatePowerbiCredentials(updatedCfg, mergedCreds, nil, s.powerbiEnvAvailable()); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	}
	secretsEnc := curSecretsBlob
	if len(newCreds) > 0 && (platform == "snowflake" || platform == "powerbi") {
		enc, eerr := secrets.Encrypt(s.deriveSecretsKey(), mergedCreds)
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
	var curCfgMap map[string]any
	_ = json.Unmarshal(cur.ConnectionConfig, &curCfgMap)
	_ = RecordAudit(ctx, s.pool.Pool, AuditEntry{
		Actor:        user,
		Action:       "service.updated",
		ResourceType: "service",
		ResourceID:   uuidString(cur.ID),
		Before: map[string]any{
			"display_name":      cur.DisplayName,
			"platform":          cur.Platform,
			"description":       cur.Description,
			"is_enabled":        cur.IsEnabled,
			"target_service_id": uuidPtrFromPg(cur.TargetServiceID),
			"connection_config": curCfgMap,
		},
		After: map[string]any{
			"display_name":      displayName,
			"platform":          platform,
			"description":       description,
			"is_enabled":        enabled,
			"target_service_id": uuidPtrFromPg(targetID),
			"connection_config": updatedCfg,
		},
		Metadata: map[string]any{
			"name":                cur.Name,
			"credentials_updated": len(newCreds) > 0,
		},
	})
	row, _ := s.pool.Queries.GetServiceByID(ctx, pgUUID(id))
	dto := serviceDTOFromRow(row)
	dto.CredentialsSet = s.credentialsConfigured(secretsEnc)
	WriteJSON(w, http.StatusOK, dto)
}

func (s *Server) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAnyGlobal(w, r, "services:manage", "ingestion:run", "admin:manage")
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service id")
		return
	}
	deleteAssets := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("delete_assets")), "true") ||
		strings.TrimSpace(r.URL.Query().Get("delete_assets")) == "1"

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

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	var assetsDeleted int64
	var dataProductsDeleted int64
	if deleteAssets {
		// Capture any upstream/downstream stub assets linked to this service's assets
		// before deleting so we can remove orphaned stubs once edges cascade.
		var candidateStubIDs []pgtype.UUID
		if stubRows, serr := tx.Query(ctx, `
			WITH target_assets AS (
				SELECT id FROM catalog_assets
				WHERE service_id = $1::uuid OR lower(service_name) = lower($2)
			),
			linked AS (
				SELECT e.source_asset_id AS id FROM lineage_edges e JOIN target_assets t ON t.id = e.target_asset_id
				UNION
				SELECT e.target_asset_id AS id FROM lineage_edges e JOIN target_assets t ON t.id = e.source_asset_id
			)
			SELECT a.id
			FROM catalog_assets a
			JOIN linked l ON l.id = a.id
			WHERE a.meta->>'stub' = 'true'
			  AND a.service_id IS NULL
			  AND a.id NOT IN (SELECT id FROM target_assets)
		`, pgUUID(id), row.Name); serr == nil {
			for stubRows.Next() {
				var sid pgtype.UUID
				if scanErr := stubRows.Scan(&sid); scanErr == nil {
					candidateStubIDs = append(candidateStubIDs, sid)
				}
			}
			stubRows.Close()
		}

		// Clean up polymorphic references (documentation & approvals) for target assets first.
		if _, err := tx.Exec(ctx, `
			DELETE FROM documentation_items
			WHERE target_type = 'catalog_asset'
			  AND target_id IN (
			      SELECT id FROM catalog_assets
			      WHERE service_id = $1::uuid OR lower(service_name) = lower($2)
			  )
		`, pgUUID(id), row.Name); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete asset documentation")
			return
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM approval_requests
			WHERE target_type = 'catalog_asset'
			  AND target_id IN (
			      SELECT id FROM catalog_assets
			      WHERE service_id = $1::uuid OR lower(service_name) = lower($2)
			  )
		`, pgUUID(id), row.Name); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete asset approval requests")
			return
		}
		// Delete marketplace data products owned by this service (cascades product assets & queries).
		if tag, err := tx.Exec(ctx, `DELETE FROM data_products WHERE service_id = $1::uuid`, pgUUID(id)); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete service data products")
			return
		} else {
			dataProductsDeleted = tag.RowsAffected()
		}
		// Delete all catalog assets belonging to this service (cascades columns, lineage, tags, profiles, quality, policies, grants, samples, DQ scores).
		if tag, err := tx.Exec(ctx, `
			DELETE FROM catalog_assets
			WHERE service_id = $1::uuid OR lower(service_name) = lower($2)
		`, pgUUID(id), row.Name); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete service catalog assets")
			return
		} else {
			assetsDeleted = tag.RowsAffected()
		}
		// Remove orphaned stub assets that were only connected to this service's deleted assets.
		if len(candidateStubIDs) > 0 {
			if tag, err := tx.Exec(ctx, `
				DELETE FROM catalog_assets a
				WHERE a.id = ANY($1::uuid[])
				  AND a.meta->>'stub' = 'true'
				  AND a.service_id IS NULL
				  AND NOT EXISTS (
				      SELECT 1 FROM lineage_edges e
				      WHERE e.source_asset_id = a.id OR e.target_asset_id = a.id
				  )
			`, candidateStubIDs); err != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to clean up orphaned stub assets")
				return
			} else {
				assetsDeleted += tag.RowsAffected()
			}
		}
	}

	deleted, derr := q.DeleteService(ctx, pgUUID(id))
	if derr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete service")
		return
	}
	if deleted == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "service.deleted",
		ResourceType: "service",
		ResourceID:   uuidString(row.ID),
		Before: map[string]any{
			"name":         row.Name,
			"display_name": row.DisplayName,
			"platform":     row.Platform,
			"is_enabled":   row.IsEnabled,
		},
		Metadata: map[string]any{
			"name":                  row.Name,
			"platform":              row.Platform,
			"delete_assets":         deleteAssets,
			"assets_deleted":        assetsDeleted,
			"data_products_deleted": dataProductsDeleted,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit service deletion")
		return
	}

	msg := "Service deleted. Catalog assets remain but are no longer linked to this service (service_id = NULL)."
	if deleteAssets {
		msg = fmt.Sprintf("Service and %d associated catalog asset(s) deleted.", assetsDeleted)
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"deleted":               true,
		"assets_deleted":        assetsDeleted,
		"data_products_deleted": dataProductsDeleted,
		"message":               msg,
	})
}
