package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	sqlcdb "lensadata/backend/internal/db"
)

type runLogEntry struct {
	Level   string         `json:"level"`
	Logger  string         `json:"logger"`
	Message string         `json:"message"`
	Extra   map[string]any `json:"extra"`
}

type runLogsPostReq struct {
	Entries []runLogEntry `json:"entries"`
}

// handlePostRunLogs receives debug log entries from the ingestion worker
// (service-token auth, same contract as /ingestion/events) and stores them for
// the run so the Ingestion UI can show the query trace. No audit log per batch.
func (s *Server) handlePostRunLogs(w http.ResponseWriter, r *http.Request) {
	provided := bearerToken(r)
	expected := s.cfg.IngestionServiceToken
	if provided == "" || expected == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
		WriteError(w, r, http.StatusUnauthorized, "unauthorized", "Invalid service token")
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if runID == "" || len(runID) > 200 {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid run_id")
		return
	}
	var req runLogsPostReq
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	if len(req.Entries) == 0 {
		WriteJSON(w, http.StatusAccepted, map[string]any{"accepted": 0})
		return
	}
	if len(req.Entries) > 500 {
		req.Entries = req.Entries[:500]
	}
	now := time.Now().UTC()
	params := make([]sqlcdb.InsertIngestionRunLogsParams, 0, len(req.Entries))
	for _, e := range req.Entries {
		lvl := strings.ToLower(strings.TrimSpace(e.Level))
		switch lvl {
		case "debug", "info", "warning", "error":
		default:
			lvl = "info"
		}
		msg := e.Message
		if len(msg) > 500 {
			msg = msg[:500]
		}
		extra := e.Extra
		if extra == nil {
			extra = map[string]any{}
		}
		extraJSON, err := json.Marshal(extra)
		if err != nil {
			extraJSON = []byte("{}")
		}
		logger := e.Logger
		if len(logger) > 100 {
			logger = logger[:100]
		}
		params = append(params, sqlcdb.InsertIngestionRunLogsParams{
			RunID:   runID,
			Ts:      pgtype.Timestamptz{Time: now, Valid: true},
			Level:   lvl,
			Logger:  logger,
			Message: msg,
			Extra:   extraJSON,
		})
	}
	if _, err := s.pool.Queries.InsertIngestionRunLogs(r.Context(), params); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to store run logs")
		return
	}
	WriteJSON(w, http.StatusAccepted, map[string]any{"accepted": len(params)})
}

// handleListRunLogs returns stored debug logs for a run (session auth).
func (s *Server) handleListRunLogs(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if !authz.Can(user.Subject, "ingestion:run", nil) && !authz.Can(user.Subject, "admin:manage", nil) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: ingestion:run")
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if runID == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid run_id")
		return
	}
	lim := 500
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			lim = min(n, 2000)
		}
	}
	var afterID int64
	if v := r.URL.Query().Get("after_id"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			afterID = n
		}
	}
	tail := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tail"))) {
	case "1", "true", "yes":
		tail = true
	}
	var rows []sqlcdb.IngestionRunLog
	var err error
	if tail {
		rows, err = s.pool.Queries.ListIngestionRunLogsTail(r.Context(), sqlcdb.ListIngestionRunLogsTailParams{
			RunID: runID, Lim: int32(lim),
		})
	} else {
		rows, err = s.pool.Queries.ListIngestionRunLogs(r.Context(), sqlcdb.ListIngestionRunLogsParams{
			RunID: runID, AfterID: afterID, Lim: int32(lim),
		})
	}
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list run logs")
		return
	}
	total, _ := s.pool.Queries.CountIngestionRunLogs(r.Context(), runID)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"id":      row.ID,
			"ts":      row.Ts.Time.UTC().Format(time.RFC3339Nano),
			"level":   row.Level,
			"logger":  row.Logger,
			"message": row.Message,
			"extra":   rawOrEmptyObject(row.Extra),
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"run_id": runID, "logs": out, "total": total})
}
