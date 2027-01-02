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
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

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

type serviceTestConfigReq struct {
	Name             string            `json:"name"`
	Platform         string            `json:"platform"`
	ConnectionConfig json.RawMessage   `json:"connection_config"`
	Credentials      map[string]string `json:"credentials"`
	// ServiceID is optional: when credentials are left blank on Edit, the stored
	// encrypted credentials for this service are used for the test.
	ServiceID string `json:"service_id"`
}

func (s *Server) callWorker(ctx context.Context, path string, payload any, timeout time.Duration) (int, []byte, error) {
	body, _ := json.Marshal(payload)
	url := strings.TrimRight(s.cfg.IngestionWorkerURL, "/") + path
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.IngestionServiceToken)
	client := s.httpClient
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, out, nil
}

func (s *Server) handleTestService(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAnyGlobal(w, r, "services:test", "services:manage", "ingestion:run", "admin:manage")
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
	if row.Platform != "snowflake" && row.Platform != "powerbi" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Connection test is only supported for snowflake and powerbi services")
		return
	}
	var cfg map[string]any
	_ = json.Unmarshal(row.ConnectionConfig, &cfg)
	cfg = s.workerConfig(cfg, s.loadSecrets(ctx, row.ID))
	if row.Platform == "powerbi" {
		s.injectPowerbiEnvCredentials(cfg)
	}
	res := s.runWorkerTest(ctx, row.Platform, cfg, row.Name, uuidString(row.ID))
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
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "service.tested",
		ResourceType: "service",
		ResourceID:   uuidString(row.ID),
		Metadata: map[string]any{
			"status": testStatus,
		},
	})
	WriteJSON(w, http.StatusOK, res)
}

// handleTestServiceConfig tests a connection using the submitted config without
// persisting anything (no service create/update, no last_test_* update).
// When reusing stored credentials via service_id, the target account, username,
// and auth_type must match the persisted service to prevent confused-deputy
// credential reuse against attacker-controlled endpoints.
func (s *Server) handleTestServiceConfig(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAnyGlobal(w, r, "services:test", "services:manage", "ingestion:run", "admin:manage")
	if !ok {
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
	if platform != "snowflake" && platform != "powerbi" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Connection test is only supported for snowflake and powerbi services")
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
	cfg = sanitizeServiceConfig(cfg)
	if platform == "snowflake" {
		if msg := validateSnowflakeConfig(cfg); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	} else {
		if msg := validatePowerbiConfig(cfg, s.powerbiEnvAvailable()); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	}
	reusedStored := false
	if len(creds) == 0 && strings.TrimSpace(req.ServiceID) != "" {
		sid, perr := uuid.Parse(strings.TrimSpace(req.ServiceID))
		if perr != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service_id")
			return
		}
		svcRow, qerr := s.pool.Queries.GetServiceByID(r.Context(), pgUUID(sid))
		if qerr != nil {
			if errors.Is(qerr, pgx.ErrNoRows) {
				WriteError(w, r, http.StatusNotFound, "not_found", "Service not found")
				return
			}
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
			return
		}
		var storedCfg map[string]any
		_ = json.Unmarshal(svcRow.ConnectionConfig, &storedCfg)
		normField := func(m map[string]any, k string) string {
			return strings.ToLower(strings.TrimSpace(asString(m[k])))
		}
		if platform == "snowflake" {
			if normField(cfg, "account") != normField(storedCfg, "account") ||
				normField(cfg, "username") != normField(storedCfg, "username") ||
				normField(cfg, "auth_type") != normField(storedCfg, "auth_type") {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error",
					"Stored credentials cannot be reused when account, username, or auth_type differs; please re-enter credentials")
				return
			}
		} else {
			if useEnv, _ := cfg["use_env_credentials"].(bool); !useEnv {
				if normField(cfg, "tenant_id") != normField(storedCfg, "tenant_id") ||
					normField(cfg, "client_id") != normField(storedCfg, "client_id") {
					WriteError(w, r, http.StatusUnprocessableEntity, "validation_error",
						"Stored credentials cannot be reused when tenant_id or client_id differs; please re-enter client_secret")
					return
				}
			}
		}
		creds = s.decryptServiceCredentials(s.loadSecrets(r.Context(), pgUUID(sid)))
		reusedStored = true
	}
	if platform == "snowflake" {
		if msg := validateCredentialsForAuth(cfg, creds, nil); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	} else {
		if msg := validatePowerbiCredentials(cfg, creds, nil, s.powerbiEnvAvailable()); msg != "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", msg)
			return
		}
	}
	// Ephemeral test: credentials are passed in memory to the worker only.
	for k, v := range creds {
		cfg[k] = v
	}
	if platform == "powerbi" {
		s.injectPowerbiEnvCredentials(cfg)
	}
	res := s.runWorkerTest(r.Context(), platform, cfg, strings.TrimSpace(req.Name), strings.TrimSpace(req.ServiceID))
	if reusedStored {
		_ = recordAuditQ(r.Context(), s.pool.Queries, AuditEntry{
			Actor:        user,
			Action:       "service.config_tested",
			ResourceType: "service",
			ResourceID:   strings.TrimSpace(req.ServiceID),
			Metadata: map[string]any{
				"ok":                        res.OK,
				"reused_stored_credentials": true,
			},
		})
	}
	WriteJSON(w, http.StatusOK, res)
}

func (s *Server) injectPowerbiEnvCredentials(cfg map[string]any) {
	if cfg == nil || s.cfg == nil {
		return
	}
	useEnv, _ := cfg["use_env_credentials"].(bool)
	if !useEnv {
		return
	}
	tid, cid, csec, _ := s.cfg.EffectivePowerBIEnvCredentials()
	if tid != "" && strings.TrimSpace(asString(cfg["tenant_id"])) == "" {
		cfg["tenant_id"] = tid
	}
	if cid != "" && strings.TrimSpace(asString(cfg["client_id"])) == "" {
		cfg["client_id"] = cid
	}
	if csec != "" && strings.TrimSpace(asString(cfg["client_secret"])) == "" {
		cfg["client_secret"] = csec
	}
}

func (s *Server) runWorkerTest(ctx context.Context, platform string, cfg map[string]any, name, serviceID string) serviceTestResponse {
	t0 := time.Now()
	workerPath := "/internal/test-snowflake"
	if platform == "powerbi" {
		workerPath = "/internal/test-powerbi"
	}
	status, respBody, callErr := s.callWorker(ctx, workerPath, map[string]any{
		"service_id":        serviceID,
		"name":              name,
		"connection_config": cfg,
	}, 150*time.Second)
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
	s.mirrorTestLogs(serviceID, name, res)
	return res
}

// mirrorTestLogs copies test-connection debug entries into the API container log
// at their real level (the worker only sees its own LOG_LEVEL). The same entries
// are already returned to the caller in the /test response for the modal viewer.
func (s *Server) mirrorTestLogs(serviceID, name string, res serviceTestResponse) {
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
	if row.Platform != "snowflake" && row.Platform != "powerbi" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Run Now is only supported for snowflake and powerbi services (use Upload Artifacts for dbt)")
		return
	}
	if !row.IsEnabled {
		WriteError(w, r, http.StatusConflict, "conflict", "Service is disabled")
		return
	}
	if row.Platform == "snowflake" && s.snowflakeRunEnqueue == nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Job enqueue is not configured")
		return
	}
	if row.Platform == "powerbi" && s.powerbiRunEnqueue == nil {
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
	runPrefix := "sf-"
	if row.Platform == "powerbi" {
		runPrefix = "pbi-"
	}
	runID := runPrefix + uuid.NewString()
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
			SourceType: row.Platform, RunID: runID, Producer: "lensadata-ui", Status: "running",
			ServiceID: row.ID, TriggeredBy: pgUUID(user.ID), Summary: []byte("{}"),
		}); cerr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record ingestion run")
			return
		}
	}
	var cfg map[string]any
	_ = json.Unmarshal(row.ConnectionConfig, &cfg)
	var jobID int64
	var jerr error
	if row.Platform == "powerbi" {
		targetName := ""
		if row.TargetServiceName.Valid {
			targetName = row.TargetServiceName.String
		}
		args := jobs.PowerbiIngestArgs{
			RunID: runID, ServiceID: uuidString(row.ID), ServiceName: row.Name,
			TargetServiceName: targetName,
			Config:            cfg, SecretsEnc: base64.StdEncoding.EncodeToString(s.loadSecrets(ctx, row.ID)),
			Fresh: fresh,
		}
		jobID, jerr = s.powerbiRunEnqueue(ctx, tx, args)
	} else {
		s.attachLineageWatermarks(ctx, row.ID, cfg)
		args := jobs.SnowflakeIngestArgs{
			RunID: runID, ServiceID: uuidString(row.ID), ServiceName: row.Name,
			Config: cfg, SecretsEnc: base64.StdEncoding.EncodeToString(s.loadSecrets(ctx, row.ID)),
			Fresh: fresh,
		}
		jobID, jerr = s.snowflakeRunEnqueue(ctx, tx, args)
	}
	if jerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to enqueue ingestion job")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "service.run_requested",
		ResourceType: "service",
		ResourceID:   uuidString(row.ID),
		Metadata: map[string]any{
			"run_id": runID, "job_id": jobID, "resume": reqBody.Resume,
		},
	})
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

// resolveUploadService resolves service_id -> FQN prefix (target service if any).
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
	if name == "" && platform != "" {
		name = strings.ToLower(strings.TrimSpace(platform))
	}
	return pgtype.UUID{}, name, nil
}
