-- Fase 4C — Ingestion run logs (debug query trace per run).

-- name: InsertIngestionRunLogs :copyfrom
INSERT INTO ingestion_run_logs (run_id, ts, level, logger, message, extra)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertIngestionRunLog :exec
INSERT INTO ingestion_run_logs (run_id, ts, level, logger, message, extra)
VALUES (@run_id, @ts, @level, @logger, @message, @extra);

-- name: ListIngestionRunLogs :many
SELECT id, run_id, ts, level, logger, message, extra
FROM ingestion_run_logs
WHERE run_id = @run_id::text
  AND id > @after_id::bigint
ORDER BY id ASC
LIMIT sqlc.arg(lim)::int;

-- name: ListIngestionRunLogsTail :many
SELECT id, run_id, ts, level, logger, message, extra
FROM (
  SELECT id, run_id, ts, level, logger, message, extra
  FROM ingestion_run_logs
  WHERE run_id = @run_id::text
  ORDER BY id DESC
  LIMIT sqlc.arg(lim)::int
) recent
ORDER BY id ASC;

-- name: CountIngestionRunLogs :one
SELECT count(*)::int AS total
FROM ingestion_run_logs
WHERE run_id = @run_id::text;
