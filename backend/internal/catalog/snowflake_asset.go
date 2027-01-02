package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

func upsertSnowflakeAsset(ctx context.Context, q *sqlcdb.Queries, serviceID pgtype.UUID, serviceName string, defaultDomainID pgtype.UUID, runID string, a SnowflakeAsset) (assetID pgtype.UUID, resolvedKey string, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries int, err error) {
	name := strings.ToLower(strings.TrimSpace(a.Name))
	database := strings.ToLower(strings.TrimSpace(a.Database))
	schemaName := strings.ToLower(strings.TrimSpace(a.Schema))
	if name == "" || database == "" || schemaName == "" {
		key := strings.ToLower(strings.TrimSpace(a.AssetKey))
		seg := splitKey(key)
		if database == "" {
			database = seg[1]
		}
		if schemaName == "" {
			schemaName = seg[2]
		}
		if name == "" {
			name = seg[3]
		}
	}
	key := BuildAssetFQN(serviceName, database, schemaName, name)
	assetType := normalizeAssetType(a.AssetType, a.TableType)
	ownerRole := strings.TrimSpace(a.SnowflakeOwnerRole)
	if ownerRole == "" {
		ownerRole = strings.TrimSpace(a.Owner)
	}

	sfMeta := map[string]any{
		"table_type":     strings.ToUpper(strings.TrimSpace(a.TableType)),
		"table_owner":    ownerRole,
		"clustering_key": a.ClusteringKey,
		"retention_time": a.RetentionTime,
		"comment":        a.Comment,
		"created_at":     a.CreatedAt,
		"last_altered":   a.LastAlteredAt,
	}
	if a.SemanticView != nil {
		sfMeta["semantic_view"] = a.SemanticView
	}
	meta := map[string]any{"snowflake": sfMeta}
	metaJSON, _ := json.Marshal(meta)

	var lastAltered pgtype.Timestamptz
	if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(a.LastAlteredAt)); perr == nil {
		lastAltered = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
	}

	// Only check pre-existing enrichment state when this is not a security_only follow-up batch.
	preExisting := false
	preOrigins := []string{}
	preStub := false
	if !a.SecurityOnly {
		if existing, gerr := q.GetCatalogAssetIDByKey(ctx, key); gerr == nil {
			preExisting = true
			if origins, oerr := q.GetCatalogAssetOriginsByID(ctx, existing); oerr == nil {
				preOrigins = origins
			}
			if isStub, serr := q.IsStubAsset(ctx, existing); serr == nil {
				preStub = isStub
			}
		}
	}

	upserted, rerr := q.UpsertSnowflakeAsset(ctx, sqlcdb.UpsertSnowflakeAssetParams{
		AssetKey:           key,
		Platform:           snowflakePlatform,
		ServiceName:        serviceName,
		ServiceID:          serviceID,
		DatabaseName:       database,
		SchemaName:         schemaName,
		Name:               name,
		AssetType:          assetType,
		TableType:          pgtype.Text{String: strings.ToUpper(strings.TrimSpace(a.TableType)), Valid: strings.TrimSpace(a.TableType) != ""},
		DomainID:           defaultDomainID,
		ManualOverrides:    []string{},
		Description:        strings.TrimSpace(a.Description),
		Meta:               metaJSON,
		Ddl:                a.DDL,
		LastAlteredAt:      lastAltered,
		RunID:              pgtype.Text{String: runID, Valid: true},
		IsSecure:           a.IsSecure,
		SnowflakeOwnerRole: ownerRole,
		SecurityOnly:       a.SecurityOnly,
	})
	if rerr != nil {
		return pgtype.UUID{}, "", 0, 0, 0, 0, 0, 0, 0, 0, rerr
	}
	assetID = upserted.ID
	resolvedKey = key
	if !a.SecurityOnly {
		assets = 1
		if preExisting && !preStub {
			hasSF := false
			hasDbt := false
			for _, o := range preOrigins {
				if o == snowflakePlatform {
					hasSF = true
				} else if o == "dbt" {
					hasDbt = true
				}
			}
			if hasDbt && !hasSF {
				enriched = 1
			}
		}
	}

	// Stats, columns, and tags are skipped on security_only follow-up batches.
	if !a.SecurityOnly {
		// Stats -> asset_profiles (only when non-nil).
		if a.RowCount != nil || a.SizeBytes != nil {
			var rc, sz pgtype.Int8
			if a.RowCount != nil {
				rc = pgtype.Int8{Int64: *a.RowCount, Valid: true}
			}
			if a.SizeBytes != nil {
				sz = pgtype.Int8{Int64: *a.SizeBytes, Valid: true}
			}
			_, _ = q.UpsertSnowflakeAssetProfile(ctx, sqlcdb.UpsertSnowflakeAssetProfileParams{
				AssetID: upserted.ID, RowCount: rc, SizeBytes: sz,
			})
		}

		// --- columns (preload once per asset to avoid N+1 per-column SELECTs) ---
		if len(a.Columns) > 0 {
			lockedCols, _ := ListManualColumnLocks(ctx, q, upserted.ID)
			existingCols := loadExistingColumnsMap(ctx, q, upserted.ID)
			pkCols := map[string]bool{}
			fkCols := map[string]*FKeyRef{}
			for _, c := range a.Columns {
				low := strings.ToLower(strings.TrimSpace(c.Name))
				if low == "" {
					continue
				}
				if c.IsPrimaryKey {
					pkCols[low] = true
				}
				if c.IsForeignKey && c.ForeignKeyRef != nil {
					fkCols[low] = c.ForeignKeyRef
				}
			}
			for _, c := range a.Columns {
				low := strings.ToLower(strings.TrimSpace(c.Name))
				if low == "" {
					continue
				}
				var ord pgtype.Int4
				if c.OrdinalPosition != nil {
					ord = pgtype.Int4{Int32: int32(*c.OrdinalPosition), Valid: true}
				}
				var nullable pgtype.Bool
				if c.IsNullable != nil {
					nullable = pgtype.Bool{Bool: *c.IsNullable, Valid: true}
				}
				var fkJSON []byte
				if ref := fkCols[low]; ref != nil {
					fkJSON, _ = json.Marshal(ref)
				}
				colMetaObj := map[string]any{
					"snowflake": map[string]any{
						"ordinal_position": c.OrdinalPosition,
						"is_nullable":      c.IsNullable,
						"default":          c.DefaultValue,
					},
				}
				for mk, mv := range c.Meta {
					if mk != "snowflake" {
						colMetaObj[mk] = mv
					}
				}
				colMeta, _ := json.Marshal(colMetaObj)
				desc := strings.TrimSpace(c.Comment)
				if existingCol, exists := existingCols[low]; exists {
					// Overwrite comment only when existing description is empty (dbt non-empty wins).
					overwrite := strings.TrimSpace(existingCol.Description) == ""
					if _, uerr := q.UpdateSnowflakeColumn(ctx, sqlcdb.UpdateSnowflakeColumnParams{
						DataType:             c.DataType,
						OrdinalPosition:      ord,
						LockedColumns:        lockedCols,
						OverwriteDescription: overwrite,
						Description:          desc,
						Meta:                 colMeta,
						IsNullable:           nullable,
						DefaultValue:         c.DefaultValue,
						IsPrimaryKey:         pkCols[low],
						IsForeignKey:         fkCols[low] != nil,
						ForeignKeyRef:        fkJSON,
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
						IsNullable:      nullable,
						DefaultValue:    pgtype.Text{String: c.DefaultValue, Valid: c.DefaultValue != ""},
						IsPrimaryKey:    pkCols[low],
						IsForeignKey:    fkCols[low] != nil,
						ForeignKeyRef:   fkJSON,
					}); ierr == nil {
						columns++
						existingCols[low] = sqlcdb.ListCatalogColumnsRow{ID: ins.ID, Name: ins.Name, Description: desc}
					}
				}
			}
		}

		// --- Snowflake object tags -> snowflake tag group ---
		if len(a.ObjectTags) > 0 {
			// Replace previous Snowflake-sourced tags for this asset.
			_, _ = q.DeleteSnowflakeTagAssignmentsForAsset(ctx, upserted.ID)
			for _, ot := range a.ObjectTags {
				tagName := strings.TrimSpace(ot.TagName)
				if tagName == "" {
					continue
				}
				val := strings.TrimSpace(ot.TagValue)
				slugBase := TagSlug(tagName)
				if slugBase == "" {
					continue
				}
				slug := slugBase
				display := tagName
				if val != "" {
					display = fmt.Sprintf("%s=%s", tagName, val)
					if valSlug := TagSlug(val); valSlug != "" {
						slug = slugBase + "__" + valSlug
					}
				}
				tag, terr := q.UpsertSnowflakeTag(ctx, sqlcdb.UpsertSnowflakeTagParams{
					Slug: slug, Name: display, Description: "Snowflake object tag",
				})
				if terr != nil {
					return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert snowflake tag %q: %w", slug, terr)
				}
				var col pgtype.Text
				if colName := strings.TrimSpace(ot.ColumnName); colName != "" {
					col = pgtype.Text{String: strings.ToLower(colName), Valid: true}
				}
				if _, ierr := q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
					AssetID:    upserted.ID,
					ColumnName: col,
					TagID:      tag.ID,
					Source:     snowflakeTagGroup,
				}); ierr != nil {
					return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("insert snowflake tag assignment %q: %w", slug, ierr)
				}
				tags++
			}
		}
	}

	// --- Policies Applied (Milestone 0) ---
	for _, pol := range a.Policies {
		pName := strings.TrimSpace(pol.PolicyName)
		pFQN := strings.ToLower(strings.TrimSpace(pol.PolicyFQN))
		if pName == "" || pFQN == "" {
			continue
		}
		pKind := normalizePolicyKind(pol.PolicyKind)
		argCols := lowerStrings(pol.RefArgColumnNames)
		if argCols == nil {
			argCols = []string{}
		}
		if _, perr := q.UpsertAssetPolicy(ctx, sqlcdb.UpsertAssetPolicyParams{
			AssetID:           upserted.ID,
			PolicyName:        pName,
			PolicyDb:          strings.TrimSpace(pol.PolicyDB),
			PolicySchema:      strings.TrimSpace(pol.PolicySchema),
			PolicyFqn:         pFQN,
			PolicyKind:        pKind,
			RefColumnName:     strings.ToLower(strings.TrimSpace(pol.RefColumnName)),
			RefArgColumnNames: argCols,
			TagDb:             strings.TrimSpace(pol.TagDB),
			TagSchema:         strings.TrimSpace(pol.TagSchema),
			TagName:           strings.TrimSpace(pol.TagName),
			TagValue:          strings.TrimSpace(pol.TagValue),
			PolicyStatus:      strings.TrimSpace(pol.PolicyStatus),
			BodyExcerpt:       strings.TrimSpace(pol.BodyExcerpt),
			Source:            snowflakePlatform,
			LastSeenRunID:     pgtype.Text{String: runID, Valid: true},
		}); perr != nil {
			return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert policy %q: %w", pFQN, perr)
		}
		policies++
	}
	if a.PoliciesIncluded {
		if _, derr := q.DeleteStaleAssetPolicies(ctx, sqlcdb.DeleteStaleAssetPoliciesParams{
			AssetID: upserted.ID,
			RunID:   runID,
		}); derr != nil {
			return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("delete stale policies: %w", derr)
		}
		_, _ = q.ResetColumnMaskedFlagsForAsset(ctx, upserted.ID)
		_, _ = q.MarkMaskedColumnsForAsset(ctx, upserted.ID)
	} else if len(a.Policies) > 0 {
		_, _ = q.MarkMaskedColumnsForAsset(ctx, upserted.ID)
	}

	// --- Security Grants (Milestone 0) ---
	for _, g := range a.Grants {
		grantee := strings.ToUpper(strings.TrimSpace(g.GranteeName))
		priv := strings.ToUpper(strings.TrimSpace(g.Privilege))
		if grantee == "" || priv == "" {
			continue
		}
		gType := normalizeGranteeType(g.GranteeType)
		if _, gerr := q.UpsertAssetGrant(ctx, sqlcdb.UpsertAssetGrantParams{
			AssetID:       upserted.ID,
			GranteeName:   grantee,
			GranteeType:   gType,
			Privilege:     priv,
			GrantOption:   g.GrantOption,
			GrantedBy:     strings.TrimSpace(g.GrantedBy),
			LastSeenRunID: pgtype.Text{String: runID, Valid: true},
		}); gerr != nil {
			return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert grant %q/%q: %w", grantee, priv, gerr)
		}
		grants++
	}
	if a.GrantsIncluded {
		if _, derr := q.DeleteStaleAssetGrants(ctx, sqlcdb.DeleteStaleAssetGrantsParams{
			AssetID: upserted.ID,
			RunID:   runID,
		}); derr != nil {
			return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("delete stale grants: %w", derr)
		}
	}

	// --- Sample Data (Milestone 1) ---
	if a.SampleDataIncluded && a.SampleData != nil {
		sd := a.SampleData
		colsVal := sd.Columns
		if colsVal == nil {
			colsVal = []map[string]any{}
		}
		rowsVal := sd.Rows
		if rowsVal == nil {
			rowsVal = []map[string]any{}
		}
		rowLim := sd.RowLimit
		if rowLim < 1 {
			rowLim = 10
		}
		if rowLim > 50 {
			rowLim = 50
		}
		redacted := lowerStrings(sd.RedactedColumns)
		if redacted == nil {
			redacted = []string{}
		}
		warns := sd.Warnings
		if warns == nil {
			warns = []string{}
		}
		var sampledAt pgtype.Timestamptz
		if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(sd.SampledAt)); perr == nil {
			sampledAt = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
		} else {
			sampledAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		}
		if _, serr := q.UpsertAssetSampleData(ctx, sqlcdb.UpsertAssetSampleDataParams{
			AssetID:         upserted.ID,
			Columns:         mustJSON(colsVal),
			Rows:            mustJSON(rowsVal),
			RowLimit:        int32(rowLim),
			RowCountSampled: int32(sd.RowCountSampled),
			RedactedColumns: redacted,
			Warnings:        warns,
			RunID:           runID,
			SampledAt:       sampledAt,
		}); serr != nil {
			return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert sample data: %w", serr)
		}
		sampled = 1
	}

	// --- Sample Queries (Milestone 1; never touches source='manual') ---
	if a.SampleQueriesIncluded {
		for _, sq := range a.SampleQueries {
			title := strings.TrimSpace(sq.Title)
			sqlText := strings.TrimSpace(sq.SQLText)
			src := strings.ToLower(strings.TrimSpace(sq.Source))
			if title == "" || sqlText == "" {
				continue
			}
			if src != "query_history" && src != "auto_template" {
				src = "query_history"
			}
			var avgMs pgtype.Int4
			if sq.AvgDurationMs != nil {
				avgMs = pgtype.Int4{Int32: int32(*sq.AvgDurationMs), Valid: true}
			}
			var lastExec pgtype.Timestamptz
			if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(sq.LastExecutedAt)); perr == nil {
				lastExec = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
			}
			if _, qerr := q.UpsertAutoSampleQuery(ctx, sqlcdb.UpsertAutoSampleQueryParams{
				AssetID:        upserted.ID,
				Title:          title,
				Description:    strings.TrimSpace(sq.Description),
				SqlText:        sqlText,
				Language:       strings.TrimSpace(sq.Language),
				Source:         src,
				ExecutionCount: int32(sq.ExecutionCount),
				AvgDurationMs:  avgMs,
				LastExecutedAt: lastExec,
				SqlHash:        NormalizeSQLHash(sqlText),
				LastSeenRunID:  pgtype.Text{String: runID, Valid: true},
			}); qerr != nil {
				return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert sample query: %w", qerr)
			}
			sampleQueries++
		}
		if _, derr := q.DeleteStaleAutoSampleQueries(ctx, sqlcdb.DeleteStaleAutoSampleQueriesParams{
			AssetID: upserted.ID,
			RunID:   runID,
		}); derr != nil {
			return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("delete stale sample queries: %w", derr)
		}
	}

	return assetID, resolvedKey, assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, nil
}

// NormalizeSQLHash computes a stable sha256 hex digest of whitespace-normalized lowercase SQL.
func NormalizeSQLHash(sqlText string) string {
	norm := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(sqlText)), " "))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

func normalizePolicyKind(kind string) string {
	switch strings.ToUpper(strings.TrimSpace(kind)) {
	case "MASKING_POLICY":
		return "MASKING_POLICY"
	case "ROW_ACCESS_POLICY":
		return "ROW_ACCESS_POLICY"
	case "AGGREGATION_POLICY":
		return "AGGREGATION_POLICY"
	case "PROJECTION_POLICY":
		return "PROJECTION_POLICY"
	case "PRIVACY_POLICY":
		return "PRIVACY_POLICY"
	default:
		return "OTHER"
	}
}

func normalizeGranteeType(gt string) string {
	switch strings.ToUpper(strings.TrimSpace(gt)) {
	case "ROLE", "DATABASE_ROLE", "USER", "SHARE":
		return strings.ToUpper(strings.TrimSpace(gt))
	case "":
		return "ROLE"
	default:
		return "OTHER"
	}
}

func lowerStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeAssetType(assetType, tableType string) string {
	at := strings.ToLower(strings.TrimSpace(assetType))
	if at == "semantic_view" {
		return "semantic_view"
	}
	if at != "" && at != "table" && at != "source" {
		return at
	}
	tt := strings.ToUpper(strings.TrimSpace(tableType))
	switch {
	case strings.Contains(tt, "SEMANTIC VIEW"):
		return "semantic_view"
	case strings.Contains(tt, "MATERIALIZED VIEW"):
		return "view"
	case strings.Contains(tt, "DYNAMIC TABLE"):
		return "table"
	case tt == "VIEW":
		return "view"
	case strings.Contains(tt, "EXTERNAL"):
		return "table"
	default:
		return "table"
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 {
		return []byte("[]")
	}
	return b
}
