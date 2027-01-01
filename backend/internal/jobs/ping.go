package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
)

// PingArgs is the arguments struct for the dummy `ping` job.
type PingArgs struct {
	Message string `json:"message"`
}

func (PingArgs) Kind() string { return "ping" }

// PingWorker executes `ping` jobs and logs that the pipeline is working.
type PingWorker struct {
	river.WorkerDefaults[PingArgs]
	Logger *slog.Logger
}

func (w *PingWorker) Work(ctx context.Context, job *river.Job[PingArgs]) error {
	msg := job.Args.Message
	if msg == "" {
		msg = "pong"
	}
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("ping_job_executed",
		"job_id", job.ID,
		"queue", job.Queue,
		"message", msg,
		"attempt", job.Attempt,
		"finished_at", time.Now().UTC().Format(time.RFC3339),
	)
	return nil
}
