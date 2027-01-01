package jobs

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

const dbUpdateTimeout = 10 * time.Second

// logRun appends one backend-originated entry to the run's log stream (best-effort)
// using a bounded background timeout.
func logRun(dbtx sqlcdb.DBTX, runID, level, loggerName, message string, extra map[string]any) {
	if dbtx == nil || runID == "" {
		return
	}
	extraJSON, _ := json.Marshal(extra)
	if extraJSON == nil {
		extraJSON = []byte("{}")
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbUpdateTimeout)
	defer cancel()
	q := sqlcdb.New(dbtx)
	_ = q.InsertIngestionRunLog(ctx, sqlcdb.InsertIngestionRunLogParams{
		RunID:   runID,
		Ts:      pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		Level:   level,
		Logger:  loggerName,
		Message: message,
		Extra:   extraJSON,
	})
}

// updateRunState updates an ingestion run's status/error/finished_at using a
// bounded background timeout so updates still succeed if the job context was canceled.
func updateRunState(dbtx sqlcdb.DBTX, logger *slog.Logger, errEvent, runID, status, errMsg string) {
	if dbtx == nil {
		return
	}
	var em pgtype.Text
	if errMsg != "" {
		if len(errMsg) > 500 {
			errMsg = errMsg[:500]
		}
		em = pgtype.Text{String: errMsg, Valid: true}
	}
	var fin pgtype.Timestamptz
	if status == "completed" || status == "failed" {
		fin = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbUpdateTimeout)
	defer cancel()
	q := sqlcdb.New(dbtx)
	if _, err := q.UpdateIngestionRunState(ctx, sqlcdb.UpdateIngestionRunStateParams{
		Status:       status,
		ErrorMessage: em,
		FinishedAt:   fin,
		RunID:        runID,
	}); err != nil && logger != nil {
		logger.Error(errEvent, "run_id", runID, "error", err)
	}
}

// httpClientOrDefault returns client if non-nil, otherwise allocates one with timeout.
func httpClientOrDefault(client *http.Client, timeout time.Duration) *http.Client {
	if client != nil {
		return client
	}
	return &http.Client{Timeout: timeout}
}
