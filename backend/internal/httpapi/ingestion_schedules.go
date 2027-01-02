package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
	"lensadata/backend/internal/schedule"
)

type ingestionScheduleDTO struct {
	ID                 string  `json:"id"`
	ServiceID          string  `json:"service_id"`
	ServiceName        string  `json:"service_name"`
	ServiceDisplayName string  `json:"service_display_name"`
	ServicePlatform    string  `json:"service_platform"`
	ServiceIsEnabled   bool    `json:"service_is_enabled"`
	Name               string  `json:"name"`
	Description        string  `json:"description"`
	CronExpr           string  `json:"cron_expr"`
	Timezone           string  `json:"timezone"`
	IsEnabled          bool    `json:"is_enabled"`
	NextRunAt          *string `json:"next_run_at"`
	LastRunAt          *string `json:"last_run_at"`
	LastRunID          *string `json:"last_run_id"`
	LastRunStatus      *string `json:"last_run_status"`
	LastSkipReason     *string `json:"last_skip_reason"`
	LastSkippedAt      *string `json:"last_skipped_at"`
	CreatedBy          *string `json:"created_by"`
	CreatedByName      *string `json:"created_by_name"`
	UpdatedBy          *string `json:"updated_by"`
	UpdatedByName      *string `json:"updated_by_name"`
	CreatedAt          string  `json:"created_at"`
	UpdatedAt          string  `json:"updated_at"`
}

type ingestionScheduleCreateReq struct {
	ServiceID   string `json:"service_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CronExpr    string `json:"cron_expr"`
	Timezone    string `json:"timezone"`
	IsEnabled   *bool  `json:"is_enabled"`
}

type ingestionSchedulePatchReq struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	CronExpr    *string `json:"cron_expr"`
	Timezone    *string `json:"timezone"`
	IsEnabled   *bool   `json:"is_enabled"`
}

type ingestionSchedulePreviewReq struct {
	CronExpr string `json:"cron_expr"`
	Timezone string `json:"timezone"`
	Count    int    `json:"count"`
}

func buildScheduleDTO(
	id, serviceID pgtype.UUID,
	serviceName, serviceDisplayName, servicePlatform string, serviceIsEnabled bool,
	name, description, cronExpr, tz string, isEnabled bool,
	nextRunAt, lastRunAt pgtype.Timestamptz,
	lastRunID, lastRunStatus, lastSkipReason pgtype.Text,
	lastSkippedAt pgtype.Timestamptz,
	createdBy pgtype.UUID, createdByName pgtype.Text,
	updatedBy pgtype.UUID, updatedByName pgtype.Text,
	createdAt, updatedAt pgtype.Timestamptz,
) ingestionScheduleDTO {
	return ingestionScheduleDTO{
		ID:                 uuidString(id),
		ServiceID:          uuidString(serviceID),
		ServiceName:        serviceName,
		ServiceDisplayName: serviceDisplayName,
		ServicePlatform:    servicePlatform,
		ServiceIsEnabled:   serviceIsEnabled,
		Name:               name,
		Description:        description,
		CronExpr:           cronExpr,
		Timezone:           tz,
		IsEnabled:          isEnabled,
		NextRunAt:          nullableTime(nextRunAt),
		LastRunAt:          nullableTime(lastRunAt),
		LastRunID:          nullableText(lastRunID),
		LastRunStatus:      nullableText(lastRunStatus),
		LastSkipReason:     nullableText(lastSkipReason),
		LastSkippedAt:      nullableTime(lastSkippedAt),
		CreatedBy:          uuidPtrFromPg(createdBy),
		CreatedByName:      nullableText(createdByName),
		UpdatedBy:          uuidPtrFromPg(updatedBy),
		UpdatedByName:      nullableText(updatedByName),
		CreatedAt:          createdAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:          updatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func scheduleDTOFromListRow(r sqlcdb.ListIngestionSchedulesRow) ingestionScheduleDTO {
	return buildScheduleDTO(
		r.ID, r.ServiceID, r.ServiceName, r.ServiceDisplayName, r.ServicePlatform, r.ServiceIsEnabled,
		r.Name, r.Description, r.CronExpr, r.Timezone, r.IsEnabled,
		r.NextRunAt, r.LastRunAt, r.LastRunID, r.LastRunStatus, r.LastSkipReason, r.LastSkippedAt,
		r.CreatedBy, r.CreatedByName, r.UpdatedBy, r.UpdatedByName, r.CreatedAt, r.UpdatedAt,
	)
}

func scheduleDTOFromGetRow(r sqlcdb.GetIngestionScheduleByIDRow) ingestionScheduleDTO {
	return buildScheduleDTO(
		r.ID, r.ServiceID, r.ServiceName, r.ServiceDisplayName, r.ServicePlatform, r.ServiceIsEnabled,
		r.Name, r.Description, r.CronExpr, r.Timezone, r.IsEnabled,
		r.NextRunAt, r.LastRunAt, r.LastRunID, r.LastRunStatus, r.LastSkipReason, r.LastSkippedAt,
		r.CreatedBy, r.CreatedByName, r.UpdatedBy, r.UpdatedByName, r.CreatedAt, r.UpdatedAt,
	)
}

func (s *Server) handleListIngestionSchedules(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAnyGlobal(w, r, "ingestion:read", "services:read", "ingestion:run", "admin:manage"); !ok {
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
	var serviceID pgtype.UUID
	if v := strings.TrimSpace(q.Get("service_id")); v != "" {
		sid, err := uuid.Parse(v)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service_id")
			return
		}
		serviceID = pgUUID(sid)
	}
	var isEnabled pgtype.Bool
	if v := strings.TrimSpace(strings.ToLower(q.Get("is_enabled"))); v != "" {
		if v == "true" || v == "1" {
			isEnabled = pgtype.Bool{Bool: true, Valid: true}
		} else if v == "false" || v == "0" {
			isEnabled = pgtype.Bool{Bool: false, Valid: true}
		}
	}
	rows, err := s.pool.Queries.ListIngestionSchedules(r.Context(), sqlcdb.ListIngestionSchedulesParams{
		ServiceID: serviceID,
		IsEnabled: isEnabled,
		Lim:       int32(lim),
		Off:       int32(off),
	})
	if err != nil {
		s.logger.Error("schedules_list_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list schedules")
		return
	}
	items := make([]ingestionScheduleDTO, 0, len(rows))
	total := 0
	for _, row := range rows {
		items = append(items, scheduleDTOFromListRow(row))
		if int(row.Total) > total {
			total = int(row.Total)
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"schedules": items,
		"total":     total,
		"limit":     lim,
		"offset":    off,
	})
}

func (s *Server) handleGetIngestionSchedule(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAnyGlobal(w, r, "ingestion:read", "services:read", "ingestion:run", "admin:manage"); !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid schedule id")
		return
	}
	row, qerr := s.pool.Queries.GetIngestionScheduleByID(r.Context(), pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Schedule not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load schedule")
		return
	}
	WriteJSON(w, http.StatusOK, scheduleDTOFromGetRow(row))
}

func (s *Server) handlePreviewIngestionSchedule(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAnyGlobal(w, r, "ingestion:read", "services:read", "services:manage", "ingestion:run", "admin:manage"); !ok {
		return
	}
	var req ingestionSchedulePreviewReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	parsed, err := schedule.Parse(req.CronExpr)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/cron_expr", Message: err.Error()})
		return
	}
	tzInput := strings.TrimSpace(req.Timezone)
	if tzInput == "" {
		tzInput = "Asia/Jakarta"
	}
	loc, tzName, err := schedule.LoadTimezone(tzInput)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/timezone", Message: err.Error()})
		return
	}
	count := req.Count
	if count <= 0 {
		count = 5
	}
	if count > 10 {
		count = 10
	}
	runs, err := parsed.NextN(time.Now().UTC(), loc, count)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/cron_expr", Message: err.Error()})
		return
	}
	nextUTC := make([]string, 0, len(runs))
	nextLocal := make([]string, 0, len(runs))
	for _, t := range runs {
		nextUTC = append(nextUTC, t.UTC().Format(time.RFC3339))
		nextLocal = append(nextLocal, t.In(loc).Format("Mon, 02 Jan 2006 15:04 MST"))
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"valid":            true,
		"normalized_cron":  parsed.Raw,
		"timezone":         tzName,
		"next_runs":        nextUTC,
		"next_runs_local":  nextLocal,
	})
}

func (s *Server) handleCreateIngestionSchedule(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAnyGlobal(w, r, "services:manage", "ingestion:run", "admin:manage")
	if !ok {
		return
	}
	var req ingestionScheduleCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	serviceID, err := uuid.Parse(strings.TrimSpace(req.ServiceID))
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Valid service_id is required", ErrorDetail{Path: "/service_id", Message: "invalid UUID"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name is required (1–120 characters)", ErrorDetail{Path: "/name", Message: "invalid name"})
		return
	}
	parsed, err := schedule.Parse(req.CronExpr)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/cron_expr", Message: err.Error()})
		return
	}
	tzInput := strings.TrimSpace(req.Timezone)
	if tzInput == "" {
		tzInput = "Asia/Jakarta"
	}
	loc, tzName, err := schedule.LoadTimezone(tzInput)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/timezone", Message: err.Error()})
		return
	}

	ctx := r.Context()
	svc, serr := s.pool.Queries.GetServiceByID(ctx, pgUUID(serviceID))
	if serr != nil {
		if errors.Is(serr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Service not found", ErrorDetail{Path: "/service_id", Message: "not found"})
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
		return
	}
	if svc.Platform != "snowflake" && svc.Platform != "powerbi" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Scheduled ingestion is supported for Snowflake and Power BI services")
		return
	}

	enabled := true
	if req.IsEnabled != nil {
		enabled = *req.IsEnabled
	}
	var nextRunAt pgtype.Timestamptz
	if enabled {
		next, nerr := parsed.Next(time.Now().UTC(), loc)
		if nerr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", nerr.Error(), ErrorDetail{Path: "/cron_expr", Message: nerr.Error()})
			return
		}
		nextRunAt = pgtype.Timestamptz{Time: next.UTC(), Valid: true}
	}

	createdID, cerr := s.pool.Queries.CreateIngestionSchedule(ctx, sqlcdb.CreateIngestionScheduleParams{
		ServiceID:   pgUUID(serviceID),
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		CronExpr:    parsed.Raw,
		Timezone:    tzName,
		IsEnabled:   enabled,
		NextRunAt:   nextRunAt,
		CreatedBy:   pgUUID(user.ID),
		UpdatedBy:   pgUUID(user.ID),
	})
	if cerr != nil {
		if strings.Contains(strings.ToLower(cerr.Error()), "duplicate") || strings.Contains(strings.ToLower(cerr.Error()), "unique") {
			WriteError(w, r, http.StatusConflict, "conflict", "A schedule with this name already exists for this service")
			return
		}
		s.logger.Error("schedule_create_failed", "request_id", RequestIDFromContext(ctx), "error", cerr)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create schedule")
		return
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "ingestion.schedule.created",
		ResourceType: "ingestion_schedule",
		ResourceID:   uuidString(createdID),
		After: map[string]any{
			"service_id": serviceID.String(), "service_name": svc.Name, "name": name, "cron_expr": parsed.Raw, "timezone": tzName, "is_enabled": enabled,
		},
		Metadata: map[string]any{
			"service_id": serviceID.String(), "service_name": svc.Name, "name": name, "cron_expr": parsed.Raw, "timezone": tzName, "is_enabled": enabled,
		},
	})
	row, gerr := s.pool.Queries.GetIngestionScheduleByID(ctx, createdID)
	if gerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to reload schedule")
		return
	}
	WriteJSON(w, http.StatusCreated, scheduleDTOFromGetRow(row))
}

func (s *Server) handlePatchIngestionSchedule(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAnyGlobal(w, r, "services:manage", "ingestion:run", "admin:manage")
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid schedule id")
		return
	}
	ctx := r.Context()
	cur, qerr := s.pool.Queries.GetIngestionScheduleByID(ctx, pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Schedule not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load schedule")
		return
	}
	var req ingestionSchedulePatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}

	name := cur.Name
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" || len(n) > 120 {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name is required (1–120 characters)", ErrorDetail{Path: "/name", Message: "invalid name"})
			return
		}
		name = n
	}
	description := cur.Description
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
	}
	cronExpr := cur.CronExpr
	if req.CronExpr != nil {
		cronExpr = strings.TrimSpace(*req.CronExpr)
	}
	parsed, err := schedule.Parse(cronExpr)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/cron_expr", Message: err.Error()})
		return
	}
	tzName := cur.Timezone
	if req.Timezone != nil && strings.TrimSpace(*req.Timezone) != "" {
		tzName = strings.TrimSpace(*req.Timezone)
	}
	loc, normalizedTZ, err := schedule.LoadTimezone(tzName)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error(), ErrorDetail{Path: "/timezone", Message: err.Error()})
		return
	}
	enabled := cur.IsEnabled
	if req.IsEnabled != nil {
		enabled = *req.IsEnabled
	}

	var nextRunAt pgtype.Timestamptz
	if enabled {
		next, nerr := parsed.Next(time.Now().UTC(), loc)
		if nerr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", nerr.Error(), ErrorDetail{Path: "/cron_expr", Message: nerr.Error()})
			return
		}
		nextRunAt = pgtype.Timestamptz{Time: next.UTC(), Valid: true}
	}

	if _, uerr := s.pool.Queries.UpdateIngestionSchedule(ctx, sqlcdb.UpdateIngestionScheduleParams{
		Name:        name,
		Description: description,
		CronExpr:    parsed.Raw,
		Timezone:    normalizedTZ,
		IsEnabled:   enabled,
		NextRunAt:   nextRunAt,
		UpdatedBy:   pgUUID(user.ID),
		ID:          pgUUID(id),
	}); uerr != nil {
		if strings.Contains(strings.ToLower(uerr.Error()), "duplicate") || strings.Contains(strings.ToLower(uerr.Error()), "unique") {
			WriteError(w, r, http.StatusConflict, "conflict", "A schedule with this name already exists for this service")
			return
		}
		s.logger.Error("schedule_update_failed", "request_id", RequestIDFromContext(ctx), "error", uerr)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update schedule")
		return
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "ingestion.schedule.updated",
		ResourceType: "ingestion_schedule",
		ResourceID:   uuidString(cur.ID),
		Before: map[string]any{
			"name": cur.Name, "cron_expr": cur.CronExpr, "timezone": cur.Timezone, "is_enabled": cur.IsEnabled,
		},
		After: map[string]any{
			"name": name, "cron_expr": parsed.Raw, "timezone": normalizedTZ, "is_enabled": enabled,
		},
		Metadata: map[string]any{
			"name": name, "cron_expr": parsed.Raw, "timezone": normalizedTZ, "is_enabled": enabled,
		},
	})
	row, _ := s.pool.Queries.GetIngestionScheduleByID(ctx, pgUUID(id))
	WriteJSON(w, http.StatusOK, scheduleDTOFromGetRow(row))
}

func (s *Server) handleDeleteIngestionSchedule(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAnyGlobal(w, r, "services:manage", "ingestion:run", "admin:manage")
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid schedule id")
		return
	}
	ctx := r.Context()
	cur, qerr := s.pool.Queries.GetIngestionScheduleByID(ctx, pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Schedule not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load schedule")
		return
	}
	deleted, derr := s.pool.Queries.DeleteIngestionSchedule(ctx, pgUUID(id))
	if derr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete schedule")
		return
	}
	if deleted == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Schedule not found")
		return
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "ingestion.schedule.deleted",
		ResourceType: "ingestion_schedule",
		ResourceID:   uuidString(cur.ID),
		Before: map[string]any{
			"name": cur.Name, "service_name": cur.ServiceName, "cron_expr": cur.CronExpr, "timezone": cur.Timezone, "is_enabled": cur.IsEnabled,
		},
		Metadata: map[string]any{
			"name": cur.Name, "service_name": cur.ServiceName,
		},
	})
	WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleTriggerIngestionSchedule(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireIngestionRun(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid schedule id")
		return
	}
	ctx := r.Context()
	sched, qerr := s.pool.Queries.GetIngestionScheduleByID(ctx, pgUUID(id))
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Schedule not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load schedule")
		return
	}
	svc, serr := s.pool.Queries.GetServiceByID(ctx, sched.ServiceID)
	if serr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load service")
		return
	}
	if svc.Platform != "snowflake" && svc.Platform != "powerbi" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Scheduled ingestion is supported for Snowflake and Power BI services")
		return
	}
	if !svc.IsEnabled {
		WriteError(w, r, http.StatusConflict, "conflict", "Service is disabled")
		return
	}
	if svc.Platform == "snowflake" && s.snowflakeRunEnqueue == nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Job enqueue is not configured")
		return
	}
	if svc.Platform == "powerbi" && s.powerbiRunEnqueue == nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Job enqueue is not configured")
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	active, aerr := q.HasActiveServiceIngestionRun(ctx, svc.ID)
	if aerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check active runs")
		return
	}
	if active {
		WriteError(w, r, http.StatusConflict, "conflict", "An ingestion run is already queued or running for this service")
		return
	}

	runPrefix := "sf-"
	if svc.Platform == "powerbi" {
		runPrefix = "pbi-"
	}
	runID := runPrefix + uuid.NewString()
	summaryJSON, _ := json.Marshal(map[string]any{
		"trigger":       "schedule_manual",
		"schedule_id":   uuidString(sched.ID),
		"schedule_name": sched.Name,
	})
	if _, cerr := q.CreateScheduledServiceIngestionRun(ctx, sqlcdb.CreateScheduledServiceIngestionRunParams{
		SourceType:  svc.Platform,
		RunID:       runID,
		Producer:    "lensadata-ui",
		Status:      "running",
		ServiceID:   svc.ID,
		ScheduleID:  sched.ID,
		TriggeredBy: pgUUID(user.ID),
		Summary:     summaryJSON,
	}); cerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record ingestion run")
		return
	}

	var cfg map[string]any
	_ = json.Unmarshal(svc.ConnectionConfig, &cfg)
	var jobID int64
	var jerr error
	if svc.Platform == "powerbi" {
		targetName := ""
		if svc.TargetServiceName.Valid {
			targetName = svc.TargetServiceName.String
		}
		args := jobs.PowerbiIngestArgs{
			RunID:             runID,
			ServiceID:         uuidString(svc.ID),
			ServiceName:       svc.Name,
			TargetServiceName: targetName,
			Config:            cfg,
			SecretsEnc:        base64.StdEncoding.EncodeToString(s.loadSecrets(ctx, svc.ID)),
			Fresh:             false,
		}
		jobID, jerr = s.powerbiRunEnqueue(ctx, tx, args)
	} else {
		s.attachLineageWatermarks(ctx, svc.ID, cfg)
		args := jobs.SnowflakeIngestArgs{
			RunID:       runID,
			ServiceID:   uuidString(svc.ID),
			ServiceName: svc.Name,
			Config:      cfg,
			SecretsEnc:  base64.StdEncoding.EncodeToString(s.loadSecrets(ctx, svc.ID)),
			Fresh:       false,
		}
		jobID, jerr = s.snowflakeRunEnqueue(ctx, tx, args)
	}
	if jerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to enqueue ingestion job")
		return
	}
	_, _ = q.MarkIngestionScheduleManualTriggered(ctx, sqlcdb.MarkIngestionScheduleManualTriggeredParams{
		LastRunID:     pgtype.Text{String: runID, Valid: true},
		LastRunStatus: pgtype.Text{String: "running", Valid: true},
		ID:            sched.ID,
	})
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "ingestion.schedule.manual_trigger",
		ResourceType: "ingestion_schedule",
		ResourceID:   uuidString(sched.ID),
		Metadata: map[string]any{
			"run_id": runID, "job_id": jobID, "service_id": uuidString(svc.ID),
		},
	})
	if cerr := tx.Commit(ctx); cerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusAccepted, serviceRunResponse{RunID: runID, JobID: jobID, Status: "running"})
}
