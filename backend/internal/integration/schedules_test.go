package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"lensadata/backend/internal/jobs"
)

func cleanupSchedulesTest(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE service_id IN (SELECT id FROM services WHERE name LIKE 'testsched-%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_schedules WHERE service_id IN (SELECT id FROM services WHERE name LIKE 'testsched-%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name LIKE 'testsched-%'`)
}

func TestIngestionSchedulesCRUDAndWorkerTick(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupSchedulesTest(t, env)
	t.Cleanup(func() { cleanupSchedulesTest(t, env) })

	admin := env.login("admin@lensadata.local")
	engineer := env.login("engineer@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")

	// Create a Snowflake service and a dbt service.
	sfID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testsched-sf", "display_name": "Test Sched SF", "platform": "snowflake",
		"connection_config": map[string]any{
			"account": "acct.example", "username": "SVC_SCHED", "auth_type": "password",
			"password": "pw", "role": "R", "warehouse": "W",
		},
	})
	dbtID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testsched-dbt", "display_name": "Test Sched dbt", "platform": "dbt",
	})

	// RBAC: norole & viewer cannot list/create schedules.
	if rec := env.do(http.MethodGet, "/api/v1/ingestion/schedules", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole list schedules: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/ingestion/schedules", nil, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer list schedules: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/schedules", map[string]any{
		"service_id": sfID, "name": "Hourly", "cron_expr": "0 * * * *",
	}, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create schedule: %d, want 403", rec.Code)
	}

	// Preview endpoint validates cron & timezone and returns 5 runs.
	prevRec := env.do(http.MethodPost, "/api/v1/ingestion/schedules/preview", map[string]any{
		"cron_expr": "0 2 * * *",
		"timezone":  "Asia/Jakarta",
		"count":     5,
	}, engineer, nil)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview schedule: %d %s", prevRec.Code, prevRec.Body.String())
	}
	var prevOut struct {
		Valid          bool     `json:"valid"`
		NormalizedCron string   `json:"normalized_cron"`
		Timezone       string   `json:"timezone"`
		NextRuns       []string `json:"next_runs"`
		NextRunsLocal  []string `json:"next_runs_local"`
	}
	_ = json.Unmarshal(prevRec.Body.Bytes(), &prevOut)
	if !prevOut.Valid || len(prevOut.NextRuns) != 5 || len(prevOut.NextRunsLocal) != 5 || prevOut.Timezone != "Asia/Jakarta" {
		t.Fatalf("unexpected preview output: %+v", prevOut)
	}

	// Validation: invalid cron, invalid tz, unsupported dbt service.
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/schedules", map[string]any{
		"service_id": sfID, "name": "Bad Cron", "cron_expr": "99 * * * *",
	}, engineer, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid cron: %d, want 422", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/schedules", map[string]any{
		"service_id": sfID, "name": "Bad TZ", "cron_expr": "0 * * * *", "timezone": "Mars/Olympus",
	}, engineer, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid tz: %d, want 422", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/schedules", map[string]any{
		"service_id": dbtID, "name": "dbt Sched", "cron_expr": "0 * * * *",
	}, engineer, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("dbt schedule: %d, want 422", rec.Code)
	}

	// Create valid schedule.
	createRec := env.do(http.MethodPost, "/api/v1/ingestion/schedules", map[string]any{
		"service_id":  sfID,
		"name":        "Daily Nightly Sync",
		"description": "Nightly metadata sync",
		"cron_expr":   "30 2 * * *",
		"timezone":    "Asia/Jakarta",
		"is_enabled":  true,
	}, engineer, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create schedule: %d %s", createRec.Code, createRec.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	schedID := created["id"].(string)
	if created["next_run_at"] == nil {
		t.Fatalf("expected non-null next_run_at on enabled schedule: %v", created)
	}

	// Duplicate name on same service returns 409.
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/schedules", map[string]any{
		"service_id": sfID, "name": "daily nightly sync", "cron_expr": "0 3 * * *",
	}, engineer, nil); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate schedule name: %d, want 409", rec.Code)
	}

	// Service DTO reflects active_schedule_count = 1 and non-null next_scheduled_run_at.
	svcRec := env.do(http.MethodGet, "/api/v1/services/"+sfID, nil, engineer, nil)
	if svcRec.Code != http.StatusOK {
		t.Fatalf("get service: %d", svcRec.Code)
	}
	var svcOut map[string]any
	_ = json.Unmarshal(svcRec.Body.Bytes(), &svcOut)
	if int(svcOut["active_schedule_count"].(float64)) != 1 || svcOut["next_scheduled_run_at"] == nil {
		t.Fatalf("expected active_schedule_count=1 & next_scheduled_run_at set, got %v", svcOut)
	}

	// Pause clears next_run_at; resume recomputes next_run_at.
	pauseRec := env.do(http.MethodPatch, "/api/v1/ingestion/schedules/"+schedID, map[string]any{
		"is_enabled": false,
	}, engineer, nil)
	if pauseRec.Code != http.StatusOK {
		t.Fatalf("pause schedule: %d %s", pauseRec.Code, pauseRec.Body.String())
	}
	var paused map[string]any
	_ = json.Unmarshal(pauseRec.Body.Bytes(), &paused)
	if paused["is_enabled"].(bool) || paused["next_run_at"] != nil {
		t.Fatalf("expected paused with null next_run_at, got %v", paused)
	}

	resumeRec := env.do(http.MethodPatch, "/api/v1/ingestion/schedules/"+schedID, map[string]any{
		"is_enabled": true,
	}, engineer, nil)
	if resumeRec.Code != http.StatusOK {
		t.Fatalf("resume schedule: %d %s", resumeRec.Code, resumeRec.Body.String())
	}
	var resumed map[string]any
	_ = json.Unmarshal(resumeRec.Body.Bytes(), &resumed)
	if !resumed["is_enabled"].(bool) || resumed["next_run_at"] == nil {
		t.Fatalf("expected resumed with next_run_at, got %v", resumed)
	}

	// Test jobs.Scheduler.Tick: force next_run_at into the past and tick!
	ctx := context.Background()
	past := time.Now().UTC().Add(-2 * time.Minute)
	if _, err := env.pool.Exec(ctx, `UPDATE ingestion_schedules SET next_run_at = $1 WHERE id = $2::uuid`, past, schedID); err != nil {
		t.Fatalf("update next_run_at to past: %v", err)
	}

	riverClient, err := river.NewClient(riverpgxv5.New(env.pool.Pool), &river.Config{})
	if err != nil {
		t.Fatalf("create river client: %v", err)
	}
	schedRunner := &jobs.Scheduler{
		Pool:   env.pool.Pool,
		Client: riverClient,
	}
	n, err := schedRunner.Tick(ctx)
	if err != nil {
		t.Fatalf("scheduler tick failed: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 schedule processed, got %d", n)
	}

	// Verify schedule was triggered: last_run_id set, status=running, next_run_at advanced to future.
	getRec := env.do(http.MethodGet, "/api/v1/ingestion/schedules/"+schedID, nil, engineer, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get schedule after tick: %d", getRec.Code)
	}
	var afterTick map[string]any
	_ = json.Unmarshal(getRec.Body.Bytes(), &afterTick)
	if afterTick["last_run_id"] == nil || afterTick["last_run_status"] != "running" {
		t.Fatalf("expected triggered run state, got %v", afterTick)
	}
	nextAt, perr := time.Parse(time.RFC3339, afterTick["next_run_at"].(string))
	if perr != nil || !nextAt.After(time.Now().UTC()) {
		t.Fatalf("expected next_run_at in the future, got %v", afterTick["next_run_at"])
	}

	// Verify ingestion run appears with schedule_id & schedule_name.
	runsRec := env.do(http.MethodGet, "/api/v1/ingestion/runs?service_id="+sfID, nil, engineer, nil)
	if runsRec.Code != http.StatusOK {
		t.Fatalf("list runs: %d", runsRec.Code)
	}
	var runsOut struct {
		Runs []map[string]any `json:"runs"`
	}
	_ = json.Unmarshal(runsRec.Body.Bytes(), &runsOut)
	if len(runsOut.Runs) != 1 || runsOut.Runs[0]["schedule_id"] != schedID || runsOut.Runs[0]["schedule_name"] != "Daily Nightly Sync" {
		t.Fatalf("expected run linked to schedule, got %+v", runsOut.Runs)
	}

	// While run is active, manual trigger returns 409 and another due tick skips with reason.
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/schedules/"+schedID+"/trigger", nil, engineer, nil); rec.Code != http.StatusConflict {
		t.Fatalf("manual trigger during active run: %d, want 409", rec.Code)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE ingestion_schedules SET next_run_at = $1 WHERE id = $2::uuid`, past, schedID); err != nil {
		t.Fatalf("reset next_run_at: %v", err)
	}
	if n2, err := schedRunner.Tick(ctx); err != nil || n2 != 1 {
		t.Fatalf("second tick: n=%d err=%v", n2, err)
	}
	getRec2 := env.do(http.MethodGet, "/api/v1/ingestion/schedules/"+schedID, nil, engineer, nil)
	var afterSkip map[string]any
	_ = json.Unmarshal(getRec2.Body.Bytes(), &afterSkip)
	if afterSkip["last_skip_reason"] == nil || afterSkip["last_skipped_at"] == nil {
		t.Fatalf("expected skip reason on overlapping run, got %v", afterSkip)
	}

	// Mark active run completed, then verify manual trigger succeeds (202).
	_, _ = env.pool.Exec(ctx, `UPDATE ingestion_runs SET status = 'completed', finished_at = now() WHERE service_id = $1::uuid`, sfID)
	trigRec := env.do(http.MethodPost, "/api/v1/ingestion/schedules/"+schedID+"/trigger", nil, engineer, nil)
	if trigRec.Code != http.StatusAccepted {
		t.Fatalf("manual trigger: %d %s", trigRec.Code, trigRec.Body.String())
	}

	// Delete schedule.
	delRec := env.do(http.MethodDelete, "/api/v1/ingestion/schedules/"+schedID, nil, engineer, nil)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete schedule: %d %s", delRec.Code, delRec.Body.String())
	}
}
