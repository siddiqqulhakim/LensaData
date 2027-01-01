package httpapi

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/catalog"
	sqlcdb "lensadata/backend/internal/db"
)

type cachedKeyResolver struct {
	hits   map[string]pgtype.UUID
	misses map[string]bool
}

func newCachedKeyResolver() *cachedKeyResolver {
	return &cachedKeyResolver{
		hits:   map[string]pgtype.UUID{},
		misses: map[string]bool{},
	}
}

func (r *cachedKeyResolver) resolve(ctx context.Context, q *sqlcdb.Queries, key string) (pgtype.UUID, bool) {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" || r.misses[k] {
		return pgtype.UUID{}, false
	}
	if id, ok := r.hits[k]; ok {
		return id, true
	}
	id, err := q.GetCatalogAssetIDByKey(ctx, k)
	if err != nil {
		r.misses[k] = true
		return pgtype.UUID{}, false
	}
	r.hits[k] = id
	return id, true
}

// collectDbtTargets resolves target asset ids and target column refs from a dbt batch.
func collectDbtTargets(ctx context.Context, q *sqlcdb.Queries, dbt *catalog.DbtFacet) ([]pgtype.UUID, []catalog.ColumnRef) {
	if dbt == nil {
		return nil, nil
	}
	res := newCachedKeyResolver()
	var targets []pgtype.UUID
	var cols []catalog.ColumnRef
	seenT := map[string]struct{}{}
	for _, e := range dbt.Edges {
		if id, ok := res.resolve(ctx, q, e.TargetAssetKey); ok {
			k := uuidString(id)
			if _, dup := seenT[k]; !dup {
				seenT[k] = struct{}{}
				targets = append(targets, id)
			}
		}
	}
	seenC := map[string]struct{}{}
	for _, ce := range dbt.ColumnEdges {
		if id, ok := res.resolve(ctx, q, ce.TargetAssetKey); ok && ce.TargetColumn != "" {
			k := uuidString(id) + "::" + strings.ToLower(ce.TargetColumn)
			if _, dup := seenC[k]; !dup {
				seenC[k] = struct{}{}
				cols = append(cols, catalog.ColumnRef{AssetID: id, Column: ce.TargetColumn})
			}
		}
	}
	return targets, cols
}

// collectQueryTargets resolves target asset ids and column refs from a query-history batch.
func collectQueryTargets(ctx context.Context, q *sqlcdb.Queries, facet *catalog.QueriesFacet) ([]pgtype.UUID, []catalog.ColumnRef) {
	if facet == nil {
		return nil, nil
	}
	res := newCachedKeyResolver()
	var targets []pgtype.UUID
	var cols []catalog.ColumnRef
	seenT := map[string]struct{}{}
	seenC := map[string]struct{}{}
	for _, ql := range facet.Queries {
		for _, e := range ql.TableEdges {
			if id, ok := res.resolve(ctx, q, e.TargetAssetKey); ok {
				k := uuidString(id)
				if _, dup := seenT[k]; !dup {
					seenT[k] = struct{}{}
					targets = append(targets, id)
				}
			}
		}
		for _, ce := range ql.ColumnEdges {
			if id, ok := res.resolve(ctx, q, ce.TargetAssetKey); ok && ce.TargetColumn != "" {
				k := uuidString(id) + "::" + strings.ToLower(ce.TargetColumn)
				if _, dup := seenC[k]; !dup {
					seenC[k] = struct{}{}
					cols = append(cols, catalog.ColumnRef{AssetID: id, Column: ce.TargetColumn})
				}
			}
		}
	}
	return targets, cols
}
