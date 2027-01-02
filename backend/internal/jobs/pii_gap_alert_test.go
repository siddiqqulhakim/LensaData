package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"lensadata/backend/internal/catalog"
)

func TestPiiGapAlertWorker(t *testing.T) {
	t.Run("noop when webhook unconfigured", func(t *testing.T) {
		w := &PiiGapAlertWorker{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
		err := w.Work(context.Background(), &river.Job[PiiGapAlertArgs]{
			JobRow: &rivertype.JobRow{ID: 1},
			Args: PiiGapAlertArgs{
				Trigger: "snowflake_ingest",
				Gaps:    []catalog.PiiGapAlertItem{{AssetFQN: "sf.db.sch.tbl", ColumnName: "email"}},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("rejects invalid webhook scheme", func(t *testing.T) {
		if _, err := ValidateAlertWebhookURL("ftp://bad.example.com/hook"); err == nil {
			t.Fatal("expected error for ftp:// webhook URL")
		}
	})

	t.Run("dispatches structured JSON payload to webhook", func(t *testing.T) {
		var received map[string]any
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				_ = json.NewDecoder(r.Body).Decode(&received)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewBufferString(`{"ok":true}`)),
					Header:     make(http.Header),
				}, nil
			}),
		}
		w := &PiiGapAlertWorker{
			WebhookURL: "https://hooks.example.com/services/test",
			HTTPClient: client,
			Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		err := w.Work(context.Background(), &river.Job[PiiGapAlertArgs]{
			JobRow: &rivertype.JobRow{ID: 2},
			Args: PiiGapAlertArgs{
				RunID:   "sf-123",
				Trigger: "snowflake_ingest",
				Gaps: []catalog.PiiGapAlertItem{
					{AssetFQN: "sf.db.sch.customers", ColumnName: "ssn", ClassificationCode: "pii", ClassificationSource: "propagated", GapType: "missing_masking_policy", Severity: 3},
				},
			},
		})
		if err != nil {
			t.Fatalf("Work failed: %v", err)
		}
		if received["event"] != "pii_policy_gaps.detected" {
			t.Fatalf("event = %v, want pii_policy_gaps.detected", received["event"])
		}
		if received["gap_count"] != float64(1) {
			t.Fatalf("gap_count = %v, want 1", received["gap_count"])
		}
	})
}
