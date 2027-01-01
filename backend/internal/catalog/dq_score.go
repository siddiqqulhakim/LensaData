package catalog

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

// SnowflakeDqScore is an optional external DQ score row ingested when
// include_dq_scores=true on a Snowflake service (default OFF).
type SnowflakeDqScore struct {
	AssetFQN        string   `json:"asset_fqn"`
	DataProductCode string   `json:"data_product_code"`
	Dimension       string   `json:"dimension"`
	ScorePct        *float64 `json:"score_pct"`
	Status          string   `json:"status"`
	TestsTotal      int      `json:"tests_total"`
	TestsPassed     int      `json:"tests_passed"`
	TestsFailed     int      `json:"tests_failed"`
	TestsWarned     int      `json:"tests_warned"`
	TestsError      int      `json:"tests_error"`
	TestsSkipped    int      `json:"tests_skipped"`
	TestsNotRun     int      `json:"tests_not_run"`
	RunID           string   `json:"run_id"`
	ComputedAt      string   `json:"computed_at"`
}

func numericFromFloat(v float64) pgtype.Numeric {
	var n pgtype.Numeric
	_ = n.Scan(strconv.FormatFloat(math.Round(v*100)/100, 'f', 2, 64))
	return n
}

func computeDqScoreAndStatus(passed, failed, warned, errored int) (pgtype.Numeric, string) {
	executed := passed + failed + warned + errored
	var score pgtype.Numeric
	if executed > 0 {
		pct := (float64(passed) / float64(executed)) * 100.0
		score = numericFromFloat(pct)
	}
	status := "pass"
	switch {
	case errored > 0:
		status = "error"
	case failed > 0:
		status = "fail"
	case warned > 0:
		status = "warn"
	case executed == 0:
		status = "not_run"
	}
	return score, status
}

// RecomputeDqCurrentScores materializes per-dimension and 'overall' scores
// into dq_current_score for the given assetIDs and sourceSystem ('dbt' or 'manual')
// inside the caller's transaction. Idempotent and cleans up stale dimensions.
func RecomputeDqCurrentScores(ctx context.Context, tx pgx.Tx, assetIDs []pgtype.UUID, runID, sourceSystem string) (int, error) {
	if len(assetIDs) == 0 {
		return 0, nil
	}
	src := strings.ToLower(strings.TrimSpace(sourceSystem))
	if src != "manual" {
		src = "dbt"
	}
	// Dedupe asset IDs
	seen := map[string]struct{}{}
	uniqueIDs := make([]pgtype.UUID, 0, len(assetIDs))
	for _, id := range assetIDs {
		if !id.Valid {
			continue
		}
		k := uuidStr(id)
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return 0, nil
	}

	q := sqlcdb.New(tx)
	rows, err := q.ListQualityAssertionAggregatesForAssets(ctx, sqlcdb.ListQualityAssertionAggregatesForAssetsParams{
		AssetIds:     uniqueIDs,
		SourceSystem: src,
	})
	if err != nil {
		return 0, fmt.Errorf("list quality assertion aggregates: %w", err)
	}

	type assetBucket struct {
		assetID    pgtype.UUID
		fqn        string
		dpCode     string
		dims       []sqlcdb.ListQualityAssertionAggregatesForAssetsRow
		total      int
		passed     int
		failed     int
		warned     int
		errored    int
		skipped    int
		notRun     int
		computedAt time.Time
	}
	byAsset := map[string]*assetBucket{}
	for _, r := range rows {
		k := uuidStr(r.AssetID)
		b, ok := byAsset[k]
		if !ok {
			b = &assetBucket{assetID: r.AssetID, fqn: r.AssetFqn, dpCode: r.DataProductCode}
			byAsset[k] = b
		}
		b.dims = append(b.dims, r)
		b.total += int(r.TestsTotal)
		b.passed += int(r.TestsPassed)
		b.failed += int(r.TestsFailed)
		b.warned += int(r.TestsWarned)
		b.errored += int(r.TestsError)
		b.skipped += int(r.TestsSkipped)
		b.notRun += int(r.TestsNotRun)
		if r.ComputedAt.Valid && r.ComputedAt.Time.After(b.computedAt) {
			b.computedAt = r.ComputedAt.Time
		}
	}

	upserted := 0
	for _, id := range uniqueIDs {
		k := uuidStr(id)
		b, ok := byAsset[k]
		if !ok {
			// Asset currently has 0 assertions for this source_system; remove stale rows.
			if _, derr := q.DeleteAllDqCurrentScoresForAssetSource(ctx, sqlcdb.DeleteAllDqCurrentScoresForAssetSourceParams{
				AssetID:      id,
				SourceSystem: src,
			}); derr != nil {
				return upserted, fmt.Errorf("delete empty dq scores: %w", derr)
			}
			continue
		}
		activeDims := make([]string, 0, len(b.dims)+1)
		for _, d := range b.dims {
			dim := strings.ToLower(strings.TrimSpace(d.Dimension))
			if dim == "" {
				dim = "general"
			}
			activeDims = append(activeDims, dim)
			score, st := computeDqScoreAndStatus(int(d.TestsPassed), int(d.TestsFailed), int(d.TestsWarned), int(d.TestsError))
			if _, uerr := q.UpsertDqCurrentScore(ctx, sqlcdb.UpsertDqCurrentScoreParams{
				AssetID:         b.assetID,
				AssetFqn:        b.fqn,
				DataProductCode: b.dpCode,
				Dimension:       dim,
				ScorePct:        score,
				Status:          st,
				TestsTotal:      d.TestsTotal,
				TestsPassed:     d.TestsPassed,
				TestsFailed:     d.TestsFailed,
				TestsWarned:     d.TestsWarned,
				TestsError:      d.TestsError,
				TestsSkipped:    d.TestsSkipped,
				TestsNotRun:     d.TestsNotRun,
				RunID:           runID,
				SourceSystem:    src,
				ComputedAt:      d.ComputedAt,
			}); uerr != nil {
				return upserted, fmt.Errorf("upsert dq score dim %q: %w", dim, uerr)
			}
			upserted++
		}
		// Overall row
		activeDims = append(activeDims, "overall")
		ovScore, ovStatus := computeDqScoreAndStatus(b.passed, b.failed, b.warned, b.errored)
		compAt := pgtype.Timestamptz{Time: b.computedAt, Valid: !b.computedAt.IsZero()}
		if _, uerr := q.UpsertDqCurrentScore(ctx, sqlcdb.UpsertDqCurrentScoreParams{
			AssetID:         b.assetID,
			AssetFqn:        b.fqn,
			DataProductCode: b.dpCode,
			Dimension:       "overall",
			ScorePct:        ovScore,
			Status:          ovStatus,
			TestsTotal:      int32(b.total),
			TestsPassed:     int32(b.passed),
			TestsFailed:     int32(b.failed),
			TestsWarned:     int32(b.warned),
			TestsError:      int32(b.errored),
			TestsSkipped:    int32(b.skipped),
			TestsNotRun:     int32(b.notRun),
			RunID:           runID,
			SourceSystem:    src,
			ComputedAt:      compAt,
		}); uerr != nil {
			return upserted, fmt.Errorf("upsert dq score overall: %w", uerr)
		}
		upserted++

		if _, derr := q.DeleteStaleDqCurrentScoreDimensions(ctx, sqlcdb.DeleteStaleDqCurrentScoreDimensionsParams{
			AssetID:      b.assetID,
			SourceSystem: src,
			ActiveDims:   activeDims,
		}); derr != nil {
			return upserted, fmt.Errorf("delete stale dq score dims: %w", derr)
		}
	}
	return upserted, nil
}

// UpsertExternalDqScores stores optional Snowflake-sourced DQ scores using
// source_system='snowflake_dq_table' without ever touching dbt or manual scores.
func UpsertExternalDqScores(ctx context.Context, tx pgx.Tx, runID string, scores []SnowflakeDqScore) (int, error) {
	if len(scores) == 0 {
		return 0, nil
	}
	q := sqlcdb.New(tx)
	assetCache := map[string]pgtype.UUID{}
	missingCache := map[string]bool{}
	count := 0
	for _, sc := range scores {
		fqn := strings.ToLower(strings.TrimSpace(sc.AssetFQN))
		if fqn == "" || missingCache[fqn] {
			continue
		}
		assetID, cached := assetCache[fqn]
		if !cached {
			id, err := q.GetCatalogAssetIDByKey(ctx, fqn)
			if err != nil {
				missingCache[fqn] = true
				continue // asset not registered in catalog
			}
			assetID = id
			assetCache[fqn] = id
		}
		dim := strings.ToLower(strings.TrimSpace(sc.Dimension))
		if dim == "" {
			dim = "overall"
		}
		st := strings.ToLower(strings.TrimSpace(sc.Status))
		switch st {
		case "pass", "warn", "fail", "error", "not_run":
		default:
			st = "not_run"
		}
		var scoreNum pgtype.Numeric
		if sc.ScorePct != nil {
			scoreNum = numericFromFloat(*sc.ScorePct)
		}
		var compAt pgtype.Timestamptz
		if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(sc.ComputedAt)); perr == nil {
			compAt = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
		}
		rid := strings.TrimSpace(sc.RunID)
		if rid == "" {
			rid = runID
		}
		if _, uerr := q.UpsertDqCurrentScore(ctx, sqlcdb.UpsertDqCurrentScoreParams{
			AssetID:         assetID,
			AssetFqn:        fqn,
			DataProductCode: strings.TrimSpace(sc.DataProductCode),
			Dimension:       dim,
			ScorePct:        scoreNum,
			Status:          st,
			TestsTotal:      int32(sc.TestsTotal),
			TestsPassed:     int32(sc.TestsPassed),
			TestsFailed:     int32(sc.TestsFailed),
			TestsWarned:     int32(sc.TestsWarned),
			TestsError:      int32(sc.TestsError),
			TestsSkipped:    int32(sc.TestsSkipped),
			TestsNotRun:     int32(sc.TestsNotRun),
			RunID:           rid,
			SourceSystem:    "snowflake_dq_table",
			ComputedAt:      compAt,
		}); uerr != nil {
			return count, fmt.Errorf("upsert external dq score %q/%q: %w", fqn, dim, uerr)
		}
		count++
	}
	return count, nil
}
