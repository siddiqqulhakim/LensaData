package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

// SnowflakeUsageExample is one curated SQL query example from a Snowflake Listing manifest.
type SnowflakeUsageExample struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	SQLText     string `json:"sql_text"`
}

// SnowflakeMarketplaceListing is one listing extracted from Snowflake Internal Marketplace
// (or opt-in TAG_DATA_PRODUCT Snowflake tag fallback).
type SnowflakeMarketplaceListing struct {
	GlobalName      string                  `json:"global_name"`
	ListingName     string                  `json:"listing_name"`
	Title           string                  `json:"title"`
	SourceSystem    string                  `json:"source_system"`
	Subtitle        string                  `json:"subtitle"`
	Description     string                  `json:"description"`
	State           string                  `json:"state"`
	Distribution    string                  `json:"distribution"`
	OwnerName       *string                 `json:"owner_name"`
	ApproverContact *string                 `json:"approver_contact"`
	SupportContact  *string                 `json:"support_contact"`
	ShareName       *string                 `json:"share_name"`
	Categories      []string                `json:"categories"`
	BusinessNeeds   []string                `json:"business_needs"`
	DataAttributes  map[string]any          `json:"data_attributes"`
	TargetAccounts  []any                   `json:"target_accounts"`
	Manifest        map[string]any          `json:"manifest"`
	Visibility      string                  `json:"visibility"`
	PublishedOn     *string                 `json:"published_on"`
	SourceUpdatedAt *string                 `json:"source_updated_at"`
	MemberAssetKeys []string                `json:"member_asset_keys"`
	UsageExamples   []SnowflakeUsageExample `json:"usage_examples"`
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

func deterministicListingSlug(globalName, listingName string) string {
	base := strings.ToLower(strings.TrimSpace(listingName))
	if base == "" {
		base = strings.ToLower(strings.TrimSpace(globalName))
	}
	slug := strings.Trim(nonSlugChars.ReplaceAllString(base, "-"), "-")
	if slug == "" {
		sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(globalName))))
		return "listing-" + hex.EncodeToString(sum[:4])
	}
	// If global_name differs materially from listing_name, keep deterministic suffix when needed
	// while preserving clean readable slugs for normal listings.
	if len(slug) > 80 {
		sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(globalName))))
		slug = strings.TrimRight(slug[:70], "-") + "-" + hex.EncodeToString(sum[:4])
	}
	return slug
}

func nullablePgText(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	v := strings.TrimSpace(*s)
	return pgtype.Text{String: v, Valid: v != ""}
}

func nullablePgTime(s *string) pgtype.Timestamptz {
	if s == nil {
		return pgtype.Timestamptz{}
	}
	raw := strings.TrimSpace(*s)
	if raw == "" {
		return pgtype.Timestamptz{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
		}
	}
	return pgtype.Timestamptz{}
}

func nonNilStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	return out
}

func mustJSONObject(v map[string]any) []byte {
	if len(v) == 0 {
		return []byte("{}")
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 {
		return []byte("{}")
	}
	return b
}

func mustJSONArray(v []any) []byte {
	if len(v) == 0 {
		return []byte("[]")
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 {
		return []byte("[]")
	}
	return b
}

// UpsertSnowflakeMarketplaceListings upserts Snowflake Internal Marketplace listings
// (and their member assets & usage examples) inside the caller's transaction.
func UpsertSnowflakeMarketplaceListings(
	ctx context.Context,
	tx pgx.Tx,
	serviceID pgtype.UUID,
	runID string,
	listings []SnowflakeMarketplaceListing,
) (int, []string, error) {
	q := sqlcdb.New(tx)
	upserted := 0
	warnings := make([]string, 0)

	for _, item := range listings {
		globalName := strings.TrimSpace(item.GlobalName)
		listingName := strings.TrimSpace(item.ListingName)
		title := strings.TrimSpace(item.Title)
		if globalName == "" || listingName == "" || title == "" {
			continue
		}
		src := strings.ToLower(strings.TrimSpace(item.SourceSystem))
		if src != "snowflake_marketplace" && src != "snowflake_tag_fallback" {
			src = "snowflake_marketplace"
		}
		state := strings.ToUpper(strings.TrimSpace(item.State))
		if state == "" {
			state = "PUBLISHED"
		}
		dist := strings.ToUpper(strings.TrimSpace(item.Distribution))
		if dist == "" {
			dist = "ORGANIZATION"
		}
		vis := strings.ToLower(strings.TrimSpace(item.Visibility))
		if vis != "public" && vis != "internal" && vis != "restricted" {
			if dist == "ORGANIZATION" {
				vis = "public"
			} else {
				vis = "internal"
			}
		}

		slug := deterministicListingSlug(globalName, listingName)
		params := sqlcdb.UpsertDataProductParams{
			ServiceID:       serviceID,
			SourceSystem:    src,
			GlobalName:      globalName,
			ListingName:     listingName,
			Slug:            slug,
			Title:           title,
			Subtitle:        strings.TrimSpace(item.Subtitle),
			Description:     strings.TrimSpace(item.Description),
			State:           state,
			Distribution:    dist,
			OwnerName:       nullablePgText(item.OwnerName),
			ApproverContact: nullablePgText(item.ApproverContact),
			SupportContact:  nullablePgText(item.SupportContact),
			ShareName:       nullablePgText(item.ShareName),
			Categories:      nonNilStringSlice(item.Categories),
			BusinessNeeds:   nonNilStringSlice(item.BusinessNeeds),
			DataAttributes:  mustJSONObject(item.DataAttributes),
			TargetAccounts:  mustJSONArray(item.TargetAccounts),
			Manifest:        mustJSONObject(item.Manifest),
			Visibility:      vis,
			PublishedOn:     nullablePgTime(item.PublishedOn),
			SourceUpdatedAt: nullablePgTime(item.SourceUpdatedAt),
			LastSeenRunID:   runID,
		}
		sp, spErr := tx.Begin(ctx)
		if spErr != nil {
			return upserted, warnings, fmt.Errorf("begin savepoint for %q: %w", globalName, spErr)
		}
		row, err := sqlcdb.New(sp).UpsertDataProduct(ctx, params)
		if err != nil {
			_ = sp.Rollback(ctx)
			// Slug collision with a different global_name: disambiguate with deterministic hash suffix.
			if strings.Contains(err.Error(), "data_products_slug_key") {
				sum := sha256.Sum256([]byte(strings.ToLower(globalName)))
				params.Slug = slug + "-" + hex.EncodeToString(sum[:3])
				row, err = q.UpsertDataProduct(ctx, params)
			}
			if err != nil {
				return upserted, warnings, fmt.Errorf("upsert data product %q: %w", globalName, err)
			}
		} else if cerr := sp.Commit(ctx); cerr != nil {
			return upserted, warnings, fmt.Errorf("commit savepoint for %q: %w", globalName, cerr)
		}

		// Resolve member_asset_keys -> catalog_assets.
		seenAssets := map[string]struct{}{}
		missingAssets := make([]string, 0)
		missingDBSet := map[string]struct{}{}
		for _, rawKey := range item.MemberAssetKeys {
			key := strings.ToLower(strings.TrimSpace(rawKey))
			if key == "" {
				continue
			}
			if _, ok := seenAssets[key]; ok {
				continue
			}
			seenAssets[key] = struct{}{}
			assetID, aerr := q.GetCatalogAssetIDByKey(ctx, key)
			resolvedFQN := key
			if aerr != nil && errors.Is(aerr, pgx.ErrNoRows) {
				// Fallback: match by (database, schema, name) in case the listing references an asset under another service prefix.
				parts := strings.Split(key, ".")
				if len(parts) >= 3 {
					if hit, ferr := q.FindCatalogAssetIDByDbSchemaName(ctx, sqlcdb.FindCatalogAssetIDByDbSchemaNameParams{
						DatabaseName: parts[len(parts)-3],
						SchemaName:   parts[len(parts)-2],
						Name:         parts[len(parts)-1],
					}); ferr == nil {
						assetID = hit.ID
						resolvedFQN = hit.AssetKey
						aerr = nil
					}
				}
			}
			if aerr != nil {
				if errors.Is(aerr, pgx.ErrNoRows) {
					parts := strings.Split(key, ".")
					shortRef := key
					if len(parts) >= 3 {
						dbName := parts[len(parts)-3]
						if dbName != "" {
							missingDBSet[dbName] = struct{}{}
						}
						shortRef = strings.Join(parts[len(parts)-3:], ".")
					}
					missingAssets = append(missingAssets, shortRef)
					continue
				}
				return upserted, warnings, fmt.Errorf("lookup member asset %q: %w", key, aerr)
			}
			if _, uerr := q.UpsertDataProductAsset(ctx, sqlcdb.UpsertDataProductAssetParams{
				ProductID:     row.ID,
				AssetID:       assetID,
				AssetFqn:      resolvedFQN,
				Role:          "primary",
				LastSeenRunID: runID,
			}); uerr != nil {
				return upserted, warnings, fmt.Errorf("upsert data product asset %q: %w", key, uerr)
			}
		}
		if len(missingAssets) > 0 {
			warnings = append(warnings, formatMissingMarketplaceAssetsWarning(title, globalName, missingAssets, missingDBSet))
		}
		if _, derr := q.DeleteStaleDataProductAssets(ctx, sqlcdb.DeleteStaleDataProductAssetsParams{
			ProductID: row.ID,
			RunID:     runID,
		}); derr != nil {
			return upserted, warnings, fmt.Errorf("delete stale data product assets: %w", derr)
		}

		// Derive domain_id from majority member assets (alphabetical tie-breaker on domain slug).
		domID, domErr := q.DeriveDataProductDomain(ctx, row.ID)
		if domErr == nil && domID.Valid {
			_ = q.UpdateDataProductDomainID(ctx, sqlcdb.UpdateDataProductDomainIDParams{
				ID:       row.ID,
				DomainID: domID,
			})
		} else if errors.Is(domErr, pgx.ErrNoRows) {
			_ = q.UpdateDataProductDomainID(ctx, sqlcdb.UpdateDataProductDomainIDParams{
				ID:       row.ID,
				DomainID: pgtype.UUID{},
			})
		}

		// Upsert usage_examples -> data_product_queries.
		for idx, ex := range item.UsageExamples {
			exTitle := strings.TrimSpace(ex.Title)
			exSQL := strings.TrimSpace(ex.SQLText)
			if exTitle == "" || exSQL == "" {
				continue
			}
			if _, qerr := q.UpsertDataProductQuery(ctx, sqlcdb.UpsertDataProductQueryParams{
				ProductID:     row.ID,
				Title:         exTitle,
				Description:   strings.TrimSpace(ex.Description),
				SqlText:       exSQL,
				Source:        "snowflake_listing",
				SqlHash:       NormalizeSQLHash(exSQL),
				DisplayOrder:  int32(idx),
				LastSeenRunID: runID,
			}); qerr != nil {
				return upserted, warnings, fmt.Errorf("upsert data product query %q: %w", exTitle, qerr)
			}
		}
		if _, derr := q.DeleteStaleDataProductQueries(ctx, sqlcdb.DeleteStaleDataProductQueriesParams{
			ProductID: row.ID,
			RunID:     runID,
		}); derr != nil {
			return upserted, warnings, fmt.Errorf("delete stale data product queries: %w", derr)
		}

		upserted++
	}

	return upserted, warnings, nil
}

func formatMissingMarketplaceAssetsWarning(title, globalName string, missingAssets []string, missingDBSet map[string]struct{}) string {
	const maxSamples = 3
	samples := missingAssets
	extra := 0
	if len(samples) > maxSamples {
		extra = len(samples) - maxSamples
		samples = samples[:maxSamples]
	}
	sampleStr := strings.Join(samples, ", ")
	if extra > 0 {
		sampleStr = fmt.Sprintf("%s (+%d more)", sampleStr, extra)
	}
	dbs := make([]string, 0, len(missingDBSet))
	for db := range missingDBSet {
		dbs = append(dbs, db)
	}
	sort.Strings(dbs)
	dbHint := ""
	if len(dbs) > 0 {
		dbHint = fmt.Sprintf(" in database(s) [%s]", strings.Join(dbs, ", "))
	}
	label := globalName
	if strings.TrimSpace(title) != "" && !strings.EqualFold(strings.TrimSpace(title), globalName) {
		label = fmt.Sprintf("%q (%s)", strings.TrimSpace(title), globalName)
	}
	return fmt.Sprintf(
		"Marketplace listing %s: %d member asset(s)%s not found in catalog yet (e.g. %s) — ensure these databases/objects are included in service scope and ingested.",
		label, len(missingAssets), dbHint, sampleStr,
	)
}
