package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/riverqueue/river"

	"lensadata/backend/internal/catalog"
)

// PiiGapAlertArgs dispatches a non-blocking webhook alert when newly detected
// open PII masking policy gaps are found.
type PiiGapAlertArgs struct {
	RunID   string                    `json:"run_id,omitempty"`
	Trigger string                    `json:"trigger"`
	Gaps    []catalog.PiiGapAlertItem `json:"gaps"`
}

func (PiiGapAlertArgs) Kind() string { return "pii_gap_alert" }

// PiiGapAlertWorker sends structured JSON alerts to ALERT_WEBHOOK_URL (compatible
// with Slack, Microsoft Teams, and generic HTTP webhooks).
type PiiGapAlertWorker struct {
	river.WorkerDefaults[PiiGapAlertArgs]
	WebhookURL string
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// ValidateAlertWebhookURL ensures only http/https webhook URLs are called.
func ValidateAlertWebhookURL(raw string) (string, error) {
	uStr := strings.TrimSpace(raw)
	if uStr == "" {
		return "", nil
	}
	u, err := url.Parse(uStr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid ALERT_WEBHOOK_URL: must be http(s) URL")
	}
	return u.String(), nil
}

func (w *PiiGapAlertWorker) Work(ctx context.Context, job *river.Job[PiiGapAlertArgs]) error {
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	target, err := ValidateAlertWebhookURL(w.WebhookURL)
	if err != nil {
		logger.Warn("pii_gap_alert_invalid_webhook", "error", err)
		return river.JobCancel(err)
	}
	if target == "" || len(job.Args.Gaps) == 0 {
		return nil
	}

	summary := fmt.Sprintf("[LensaData] %d new unmasked PII column gap(s) detected (trigger: %s)", len(job.Args.Gaps), job.Args.Trigger)
	payload := map[string]any{
		"event":      "pii_policy_gaps.detected",
		"text":       summary, // Slack / MS Teams generic text compatibility
		"run_id":     job.Args.RunID,
		"trigger":    job.Args.Trigger,
		"gap_count":  len(job.Args.Gaps),
		"gaps":       job.Args.Gaps,
		"created_at": time.Now().UTC().Format(time.RFC3339),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return river.JobCancel(fmt.Errorf("marshal pii gap alert: %w", err))
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return river.JobCancel(fmt.Errorf("build webhook request: %w", err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "LensaData-PII-Compliance-Alert/1.0")

	client := httpClientOrDefault(w.HTTPClient, 10*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		logger.Warn("pii_gap_alert_webhook_failed", "error", err, "gap_count", len(job.Args.Gaps))
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		logger.Warn("pii_gap_alert_webhook_status", "status", resp.StatusCode, "gap_count", len(job.Args.Gaps))
		return fmt.Errorf("alert webhook returned status %d", resp.StatusCode)
	}
	logger.Info("pii_gap_alert_sent", "gap_count", len(job.Args.Gaps), "trigger", job.Args.Trigger)
	return nil
}
