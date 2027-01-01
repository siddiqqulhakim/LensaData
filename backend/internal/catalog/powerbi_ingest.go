package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

// IngestPowerbiBatch merges a Power BI metadata batch into the catalog inside
// the caller's transaction, honoring LensaData's zero-data-loss merge contract:
//   - manual edits in manual_overrides are never overwritten
//   - metadata namespaces merge under meta.powerbi via merge_asset_meta()
//   - lineage edges connect upstream warehouse tables -> datasets -> reports -> dashboards
//     and reconcile PII/sensitivity propagation downstream
//   - stale assets not seen in the finalized run scope are soft-marked, never deleted.
func IngestPowerbiBatch(ctx context.Context, tx pgx.Tx, runID, producer, eventType string, facet PowerbiFacet) (PowerbiIngestResult, error) {
	if strings.TrimSpace(runID) == "" {
		return PowerbiIngestResult{}, errors.New("run_id is required for powerbi ingestion")
	}
	q := sqlcdb.New(tx)
	res := PowerbiIngestResult{Warnings: []string{}}

	serviceID, serviceName, okService, err := resolveSnowflakeService(ctx, q, facet.ServiceID, facet.Service)
	if err != nil {
		return PowerbiIngestResult{}, err
	}
	if !okService {
		return PowerbiIngestResult{}, fmt.Errorf("powerbi service %q not found", facet.Service)
	}
	defaultDomainID, derr := resolveDomainID(ctx, q, defaultDomain)
	if derr != nil {
		return PowerbiIngestResult{}, derr
	}

	prevAssets, prevStale, prevEdges, prevColEdges := 0, 0, 0, 0
	prevWarnings := []string{}
	run, err := q.GetIngestionRunForUpdate(ctx, runID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return PowerbiIngestResult{}, fmt.Errorf("get ingestion run: %w", err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		_, ierr := q.InsertIngestionRun(ctx, sqlcdb.InsertIngestionRunParams{
			SourceType: "powerbi",
			RunID:      runID,
			Producer:   producer,
			Status:     "running",
			Summary:    []byte("{}"),
		})
		if ierr != nil {
			return PowerbiIngestResult{}, fmt.Errorf("insert ingestion run: %w", ierr)
		}
	} else {
		prevAssets = int(run.AssetsUpserted)
		prevStale = int(run.AssetsStale)
		prevEdges = int(run.EdgesUpserted)
		prevColEdges = int(run.ColumnEdgesUpserted)
		if len(run.Warnings) > 0 {
			_ = json.Unmarshal(run.Warnings, &prevWarnings)
		}
	}

	edgeCache := map[string]snowflakeEdgeAssetEntry{}
	for _, a := range facet.Assets {
		aid, resolvedKey, upserted, colCount, tagCount, aerr := upsertPowerbiAsset(ctx, q, serviceID, serviceName, defaultDomainID, runID, a)
		if aerr != nil {
			return PowerbiIngestResult{}, fmt.Errorf("upsert powerbi asset %q: %w", a.AssetKey, aerr)
		}
		if aid.Valid && resolvedKey != "" {
			edgeCache[resolvedKey] = snowflakeEdgeAssetEntry{id: aid, isStub: false, stubKnown: true}
		}
		res.AssetsUpserted += upserted
		res.ColumnsUpserted += colCount
		res.TagsUpserted += tagCount
	}
	res.Warnings = append(res.Warnings, facet.Warnings...)

	var propagateTargets []pgtype.UUID
	seenTarget := map[string]struct{}{}
	addTarget := func(id pgtype.UUID) {
		k := uuidStr(id)
		if _, ok := seenTarget[k]; !ok {
			seenTarget[k] = struct{}{}
			propagateTargets = append(propagateTargets, id)
		}
	}
	if len(facet.Edges) > 0 || len(facet.ColumnEdges) > 0 {
		e, ce, colTargets, perr := processPowerbiEdges(ctx, q, serviceID, serviceName, defaultDomainID, runID, facet, edgeCache, addTarget)
		if perr != nil {
			return PowerbiIngestResult{}, perr
		}
		res.EdgesUpserted += e
		res.ColumnEdgesUpserted += ce
		if len(propagateTargets) > 0 || len(colTargets) > 0 {
			if _, rerr := ReconcileForEdges(ctx, tx, propagateTargets, colTargets); rerr != nil {
				return PowerbiIngestResult{}, fmt.Errorf("reconcile powerbi lineage: %w", rerr)
			}
		}
	}

	if facet.Finalize || facet.IsFinal {
		stale, serr := markPowerbiStale(ctx, q, serviceID, runID, facet.Scope)
		if serr != nil {
			return PowerbiIngestResult{}, serr
		}
		res.AssetsStale = stale
	}

	summaryJSON, _ := json.Marshal(map[string]any{
		"powerbi": map[string]any{
			"assets_upserted":       res.AssetsUpserted,
			"assets_stale":          res.AssetsStale,
			"columns":               res.ColumnsUpserted,
			"tags":                  res.TagsUpserted,
			"edges_upserted":        res.EdgesUpserted,
			"column_edges_upserted": res.ColumnEdgesUpserted,
		},
		"warnings": res.Warnings,
	})
	updStatus := "running"
	var finishedAt pgtype.Timestamptz
	errorMessage := pgtype.Text{}
	if facet.Finalize || facet.IsFinal {
		updStatus = "completed"
		if eventType == "FAIL" || eventType == "ABORT" {
			updStatus = "failed"
			errorMessage = pgtype.Text{String: "powerbi event " + eventType, Valid: true}
		}
		finishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	allWarnings := append(append([]string{}, prevWarnings...), res.Warnings...)
	totalAssets := prevAssets + res.AssetsUpserted
	totalStale := prevStale
	if res.AssetsStale > 0 {
		totalStale = res.AssetsStale
	}
	totalEdges := prevEdges + res.EdgesUpserted
	totalColEdges := prevColEdges + res.ColumnEdgesUpserted

	if _, uerr := q.UpdateSnowflakeRunProgress(ctx, sqlcdb.UpdateSnowflakeRunProgressParams{
		Status:              updStatus,
		AssetsUpserted:      int32(totalAssets),
		AssetsEnriched:      0,
		AssetsStale:         int32(totalStale),
		EdgesUpserted:       int32(totalEdges),
		ColumnEdgesUpserted: int32(totalColEdges),
		Warnings:            mustJSON(allWarnings),
		Summary:             summaryJSON,
		ErrorMessage:        errorMessage,
		FinishedAt:          finishedAt,
		RunID:               runID,
	}); uerr != nil {
		return PowerbiIngestResult{}, fmt.Errorf("update ingestion run: %w", uerr)
	}
	return res, nil
}

func normalizePowerbiAssetType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "dataset", "semantic_model":
		return "dataset"
	case "report":
		return "report"
	case "dashboard":
		return "dashboard"
	case "dataflow":
		return "dataflow"
	default:
		return "dataset"
	}
}

func upsertPowerbiAsset(
	ctx context.Context,
	q *sqlcdb.Queries,
	serviceID pgtype.UUID,
	serviceName string,
	defaultDomainID pgtype.UUID,
	runID string,
	a PowerbiAsset,
) (assetID pgtype.UUID, resolvedKey string, assets, columns, tags int, err error) {
	wsSlug := strings.ToLower(strings.TrimSpace(a.WorkspaceSlug))
	schemaName := strings.ToLower(strings.TrimSpace(a.Schema))
	name := strings.ToLower(strings.TrimSpace(a.Name))
	if wsSlug == "" || schemaName == "" || name == "" {
		seg := splitKey(strings.ToLower(strings.TrimSpace(a.AssetKey)))
		if wsSlug == "" {
			wsSlug = seg[1]
		}
		if schemaName == "" {
			schemaName = seg[2]
		}
		if name == "" {
			name = seg[3]
		}
	}
	key := BuildAssetFQN(serviceName, wsSlug, schemaName, name)
	assetType := normalizePowerbiAssetType(a.AssetType)

	pbiMeta := map[string]any{
		"workspace_id":      strings.TrimSpace(a.WorkspaceID),
		"workspace_name":    strings.TrimSpace(a.WorkspaceName),
		"object_id":         strings.TrimSpace(a.ObjectID),
		"display_name":      strings.TrimSpace(a.DisplayName),
		"asset_type":        assetType,
		"web_url":           strings.TrimSpace(a.WebURL),
		"endorsement":       strings.TrimSpace(a.Endorsement),
		"sensitivity_label": strings.TrimSpace(a.SensitivityLabel),
		"configured_by":     strings.TrimSpace(a.ConfiguredBy),
		"created_at":        strings.TrimSpace(a.CreatedAt),
		"modified_at":       strings.TrimSpace(a.ModifiedAt),
	}
	for mk, mv := range a.Meta {
		if _, exists := pbiMeta[mk]; !exists {
			pbiMeta[mk] = mv
		}
	}
	metaJSON, _ := json.Marshal(map[string]any{"powerbi": pbiMeta})

	var lastAltered pgtype.Timestamptz
	for _, ts := range []string{a.ModifiedAt, a.CreatedAt} {
		if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(ts)); perr == nil {
			lastAltered = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
			break
		}
	}

	tableType := strings.ToUpper(assetType)
	upserted, rerr := q.UpsertPowerbiAsset(ctx, sqlcdb.UpsertPowerbiAssetParams{
		AssetKey:        key,
		ServiceName:     serviceName,
		ServiceID:       serviceID,
		DatabaseName:    wsSlug,
		SchemaName:      schemaName,
		Name:            name,
		AssetType:       assetType,
		TableType:       pgtype.Text{String: tableType, Valid: tableType != ""},
		DomainID:        defaultDomainID,
		ManualOverrides: []string{},
		Description:     strings.TrimSpace(a.Description),
		Meta:            metaJSON,
		Ddl:             a.DDL,
		LastAlteredAt:   lastAltered,
		RunID:           pgtype.Text{String: runID, Valid: true},
	})
	if rerr != nil {
		return pgtype.UUID{}, "", 0, 0, 0, rerr
	}
	assetID = upserted.ID
	resolvedKey = key
	assets = 1

	// --- columns & DAX measures ---
	if len(a.Columns) > 0 {
		lockedCols, _ := ListManualColumnLocks(ctx, q, upserted.ID)
		existingCols := loadExistingColumnsMap(ctx, q, upserted.ID)
		for _, c := range a.Columns {
			low := strings.ToLower(strings.TrimSpace(c.Name))
			if low == "" {
				continue
			}
			var ord pgtype.Int4
			if c.OrdinalPosition != nil {
				ord = pgtype.Int4{Int32: int32(*c.OrdinalPosition), Valid: true}
			}
			colMetaObj := map[string]any{"powerbi": c.Meta}
			if c.Meta == nil {
				colMetaObj["powerbi"] = map[string]any{}
			}
			colMeta, _ := json.Marshal(colMetaObj)
			desc := strings.TrimSpace(c.Description)
			if existingCol, exists := existingCols[low]; exists {
				overwrite := strings.TrimSpace(existingCol.Description) == ""
				if _, uerr := q.UpdateSnowflakeColumn(ctx, sqlcdb.UpdateSnowflakeColumnParams{
					DataType:             c.DataType,
					OrdinalPosition:      ord,
					LockedColumns:        lockedCols,
					OverwriteDescription: overwrite,
					Description:          desc,
					Meta:                 colMeta,
					IsNullable:           pgtype.Bool{},
					DefaultValue:         "",
					IsPrimaryKey:         false,
					IsForeignKey:         false,
					ForeignKeyRef:        nil,
					ID:                   existingCol.ID,
				}); uerr == nil {
					columns++
				}
			} else {
				if ins, ierr := q.InsertSnowflakeColumn(ctx, sqlcdb.InsertSnowflakeColumnParams{
					AssetID:         upserted.ID,
					Name:            low,
					OrdinalPosition: ord,
					DataType:        pgtype.Text{String: c.DataType, Valid: c.DataType != ""},
					LockedColumns:   lockedCols,
					Description:     desc,
					Meta:            colMeta,
					IsNullable:      pgtype.Bool{},
					DefaultValue:    pgtype.Text{},
					IsPrimaryKey:    false,
					IsForeignKey:    false,
					ForeignKeyRef:   nil,
				}); ierr == nil {
					columns++
					existingCols[low] = sqlcdb.ListCatalogColumnsRow{ID: ins.ID, Name: ins.Name, Description: desc}
				}
			}
		}
	}

	// --- Power BI tags (endorsement, sensitivity label, workspace) ---
	tagNames := collectPowerbiTags(a)
	_, _ = q.DeletePowerbiTagAssignmentsForAsset(ctx, upserted.ID)
	for _, rawTag := range tagNames {
		slug := TagSlug(rawTag)
		if slug == "" {
			continue
		}
		tag, terr := q.UpsertPowerbiTag(ctx, sqlcdb.UpsertPowerbiTagParams{
			Slug:        slug,
			Name:        rawTag,
			Description: "Power BI metadata tag",
		})
		if terr != nil {
			continue
		}
		_, _ = q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
			AssetID:    upserted.ID,
			ColumnName: pgtype.Text{},
			TagID:      tag.ID,
			Source:     powerbiTagGroup,
		})
		tags++
	}

	return assetID, resolvedKey, assets, columns, tags, nil
}

func collectPowerbiTags(a PowerbiAsset) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(a.Tags)+2)
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		low := strings.ToLower(t)
		if _, ok := seen[low]; ok {
			return
		}
		seen[low] = struct{}{}
		out = append(out, t)
	}
	if e := strings.TrimSpace(a.Endorsement); e != "" && !strings.EqualFold(e, "none") {
		add("endorsement:" + strings.ToLower(e))
	}
	for _, t := range a.Tags {
		add(t)
	}
	return out
}

func ensurePowerbiEdgeAsset(
	ctx context.Context,
	q *sqlcdb.Queries,
	cache map[string]snowflakeEdgeAssetEntry,
	key string,
	hintPlatform string,
	serviceID pgtype.UUID,
	serviceName string,
	defaultDomainID pgtype.UUID,
	runID string,
) (pgtype.UUID, error) {
	if entry, ok := cache[key]; ok && entry.id.Valid {
		return entry.id, nil
	}
	id, err := q.GetCatalogAssetIDByKey(ctx, key)
	if err == nil {
		cache[key] = snowflakeEdgeAssetEntry{id: id}
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, err
	}
	seg := splitKey(key)
	platform := strings.ToLower(strings.TrimSpace(hintPlatform))
	assetType := "table"
	var svcID pgtype.UUID
	if seg[0] == strings.ToLower(serviceName) {
		svcID = serviceID
		platform = powerbiPlatform
		assetType = normalizePowerbiAssetType(seg[2])
	} else {
		if svc, serr := q.GetServiceByName(ctx, seg[0]); serr == nil {
			svcID = svc.ID
			if platform == "" {
				platform = svc.Platform
			}
		}
		if platform == "" {
			platform = "snowflake"
		}
	}
	metaJSON, _ := json.Marshal(map[string]any{"stub": true})
	stubID, serr := q.UpsertPowerbiStubAsset(ctx, sqlcdb.UpsertPowerbiStubAssetParams{
		AssetKey:     key,
		Platform:     platform,
		ServiceName:  seg[0],
		ServiceID:    svcID,
		DatabaseName: seg[1],
		SchemaName:   seg[2],
		Name:         seg[3],
		AssetType:    assetType,
		DomainID:     defaultDomainID,
		Meta:         metaJSON,
		RunID:        pgtype.Text{String: runID, Valid: true},
	})
	if serr != nil {
		return pgtype.UUID{}, serr
	}
	cache[key] = snowflakeEdgeAssetEntry{id: stubID, isStub: true, stubKnown: true}
	return stubID, nil
}

func processPowerbiEdges(
	ctx context.Context,
	q *sqlcdb.Queries,
	serviceID pgtype.UUID,
	serviceName string,
	defaultDomainID pgtype.UUID,
	runID string,
	facet PowerbiFacet,
	cache map[string]snowflakeEdgeAssetEntry,
	addTarget func(pgtype.UUID),
) (edgesInserted, colEdgesInserted int, colTargets []ColumnRef, err error) {
	for _, e := range facet.Edges {
		sourceKey := strings.ToLower(strings.TrimSpace(e.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(e.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) {
			return 0, 0, nil, fmt.Errorf("invalid powerbi lineage asset key: %q -> %q", sourceKey, targetKey)
		}
		if sourceKey == targetKey {
			continue
		}
		edgeSource := strings.TrimSpace(e.EdgeSource)
		if edgeSource != "powerbi_datasource" {
			edgeSource = "powerbi_lineage"
		}
		sourceID, serr := ensurePowerbiEdgeAsset(ctx, q, cache, sourceKey, e.SourcePlatform, serviceID, serviceName, defaultDomainID, runID)
		if serr != nil {
			return 0, 0, nil, fmt.Errorf("resolve powerbi lineage source %q: %w", sourceKey, serr)
		}
		targetID, terr := ensurePowerbiEdgeAsset(ctx, q, cache, targetKey, powerbiPlatform, serviceID, serviceName, defaultDomainID, runID)
		if terr != nil {
			return 0, 0, nil, fmt.Errorf("resolve powerbi lineage target %q: %w", targetKey, terr)
		}
		if _, ierr := q.InsertLineageEdge(ctx, sqlcdb.InsertLineageEdgeParams{
			SourceAssetID: sourceID,
			TargetAssetID: targetID,
			EdgeSource:    edgeSource,
		}); ierr != nil {
			return 0, 0, nil, fmt.Errorf("insert powerbi lineage edge: %w", ierr)
		}
		edgesInserted++
		addTarget(targetID)
	}

	for _, ce := range facet.ColumnEdges {
		sourceKey := strings.ToLower(strings.TrimSpace(ce.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(ce.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) || sourceKey == targetKey {
			continue
		}
		sourceID, okSrc, serr := lookupNonStubAsset(ctx, q, cache, sourceKey)
		if serr != nil {
			return 0, 0, nil, serr
		}
		if !okSrc {
			continue
		}
		targetID, okTgt, terr := lookupNonStubAsset(ctx, q, cache, targetKey)
		if terr != nil {
			return 0, 0, nil, terr
		}
		if !okTgt {
			continue
		}
		sourceCol := strings.ToLower(strings.TrimSpace(ce.SourceColumn))
		targetCol := strings.ToLower(strings.TrimSpace(ce.TargetColumn))
		if sourceCol == "" || targetCol == "" {
			continue
		}
		transform := strings.TrimSpace(ce.Transform)
		if transform != "Direct" && transform != "Derived" && transform != "SQL" && transform != "Native" {
			transform = "Direct"
		}
		edgeSource := strings.TrimSpace(ce.EdgeSource)
		if edgeSource != "powerbi_datasource" {
			edgeSource = "powerbi_lineage"
		}
		if _, ierr := q.InsertLineageColumnEdge(ctx, sqlcdb.InsertLineageColumnEdgeParams{
			FromAssetID: sourceID,
			FromColumn:  sourceCol,
			ToAssetID:   targetID,
			ToColumn:    targetCol,
			EdgeSource:  edgeSource,
			Transform:   transform,
		}); ierr != nil {
			return 0, 0, nil, fmt.Errorf("insert powerbi column lineage edge: %w", ierr)
		}
		colEdgesInserted++
		addTarget(targetID)
		colTargets = append(colTargets, ColumnRef{AssetID: targetID, Column: targetCol})
	}
	return edgesInserted, colEdgesInserted, colTargets, nil
}

func markPowerbiStale(ctx context.Context, q *sqlcdb.Queries, serviceID pgtype.UUID, runID string, scope PowerbiScope) (int, error) {
	_, _ = q.ResetStaleForSeenRun(ctx, sqlcdb.ResetStaleForSeenRunParams{ServiceID: serviceID, RunID: runID})

	workspaces := lowerStrings(scope.Workspaces)
	rows, err := q.ListCatalogAssetsByServiceForStale(ctx, sqlcdb.ListCatalogAssetsByServiceForStaleParams{
		ServiceID: serviceID,
		RunID:     pgtype.Text{String: runID, Valid: true},
		Databases: workspaces,
		Schemas:   nil,
	})
	if err != nil {
		return 0, fmt.Errorf("list stale powerbi assets: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	changed, err := q.MarkCatalogAssetsStale(ctx, ids)
	if err != nil {
		return 0, fmt.Errorf("mark stale powerbi assets: %w", err)
	}
	return int(changed), nil
}
