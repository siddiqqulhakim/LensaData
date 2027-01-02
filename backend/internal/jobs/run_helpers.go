package jobs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/secrets"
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

// decryptJobSecrets decodes and decrypts a base64-encoded AES-256-GCM secrets_enc
// blob from job arguments, trying primaryKey first and falling back to fallbackKey
// (derived from SESSION_SECRET when SECRETS_ENCRYPTION_KEY was configured later).
// Returns (nil, nil) when encoded is empty.
func decryptJobSecrets(encoded string, primaryKey, fallbackKey []byte) (map[string]string, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, nil
	}
	if len(primaryKey) == 0 && len(fallbackKey) == 0 {
		return nil, errors.New("no secrets encryption key configured")
	}
	blob, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("base64 decode secrets_enc: %w", err)
	}
	var primaryErr error
	if len(primaryKey) > 0 {
		creds, derr := secrets.Decrypt(primaryKey, blob)
		if derr == nil {
			return creds, nil
		}
		primaryErr = derr
	}
	if len(fallbackKey) > 0 && !bytes.Equal(fallbackKey, primaryKey) {
		creds, ferr := secrets.Decrypt(fallbackKey, blob)
		if ferr == nil {
			return creds, nil
		}
		if primaryErr != nil {
			return nil, fmt.Errorf("decrypt with primary and fallback keys: %w", primaryErr)
		}
		return nil, fmt.Errorf("decrypt with fallback key: %w", ferr)
	}
	return nil, fmt.Errorf("decrypt with primary key: %w", primaryErr)
}
