package httpapi

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

type graphNodeDTO struct {
	ID                  string           `json:"id"`
	AssetKey            string           `json:"asset_key"`
	Name                string           `json:"name"`
	AssetType           string           `json:"asset_type"`
	Platform            string           `json:"platform,omitempty"`
	SourceOrigin        []string         `json:"source_origin,omitempty"`
	ServiceName         string           `json:"service_name,omitempty"`
	DatabaseName        string           `json:"database_name,omitempty"`
	SchemaName          string           `json:"schema_name,omitempty"`
	IsStub              bool             `json:"is_stub,omitempty"`
	DomainID            *string          `json:"domain_id"`
	DomainSlug          *string          `json:"domain_slug"`
	DomainName          *string          `json:"domain_name"`
	Level               int              `json:"level"`
	Columns             []graphColumnDTO `json:"columns"`
	CertificationStatus string           `json:"certification_status"`
	Tier                *string          `json:"tier"`
	HasPii              bool             `json:"has_pii"`
}

type graphColumnDTO struct {
	Name     string  `json:"name"`
	DataType *string `json:"data_type"`
}

type graphEdgeDTO struct {
	From        string   `json:"from"`
	To          string   `json:"to"`
	EdgeSource  string   `json:"edge_source,omitempty"`
	EdgeSources []string `json:"edge_sources,omitempty"`
}

type graphColumnEdgeDTO struct {
	From        string   `json:"from"`
	FromCol     string   `json:"from_column"`
	To          string   `json:"to"`
	ToCol       string   `json:"to_column"`
	Transform   string   `json:"transform"`
	EdgeSource  string   `json:"edge_source,omitempty"`
	EdgeSources []string `json:"edge_sources,omitempty"`
}

type lineageMetaDTO struct {
	SourcesAvailable        []string `json:"sources_available"`
	AccountUsageLatencyNote string   `json:"account_usage_latency_note"`
}

type lineageGraphDTO struct {
	Nodes       []graphNodeDTO       `json:"nodes"`
	Edges       []graphEdgeDTO       `json:"edges"`
	ColumnEdges []graphColumnEdgeDTO `json:"column_edges"`
	Truncated   bool                 `json:"truncated"`
	LineageMeta *lineageMetaDTO      `json:"lineage_meta,omitempty"`
}

const maxGraphNodes = 200

// lineageSourcePriority ranks lineage edge sources from highest to lowest authority.
var lineageSourcePriority = map[string]int{
	"dbt":                      5,
	"snowflake_ddl":            4,
	"snowflake_semantic_view":  4,
	"powerbi_lineage":          4,
	"snowflake_dependency":     3,
	"powerbi_datasource":       3,
	"query_history":            2,
	"snowflake_access_history": 2,
	"snowflake_get_lineage":    1,
}

func compareLineageSources(a, b string) int {
	if c := cmp.Compare(lineageSourcePriority[b], lineageSourcePriority[a]); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}

func sortLineageSourceSet(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for src := range set {
		if src != "" {
			out = append(out, src)
		}
	}
	slices.SortFunc(out, compareLineageSources)
	return out
}

func appendUniqueLineageSource(list []string, src string) []string {
	if src == "" {
		return list
	}
	if slices.Contains(list, src) {
		return list
	}
	list = append(list, src)
	slices.SortFunc(list, compareLineageSources)
	return list
}

type rawTableEdge struct {
	from, to, source string
}

// dedupeTableEdges merges parallel edges per (from, to), keeping the highest-priority
// source as EdgeSource and collecting all unique sources in priority order.
func dedupeTableEdges(raw []rawTableEdge, allSources map[string]struct{}) []graphEdgeDTO {
	edges := make([]graphEdgeDTO, 0)
	idxByPair := map[string]int{}
	for _, e := range raw {
		if e.source != "" && allSources != nil {
			allSources[e.source] = struct{}{}
		}
		pair := e.from + ">" + e.to
		if idx, ok := idxByPair[pair]; ok {
			edges[idx].EdgeSources = appendUniqueLineageSource(edges[idx].EdgeSources, e.source)
			if lineageSourcePriority[e.source] > lineageSourcePriority[edges[idx].EdgeSource] {
				edges[idx].EdgeSource = e.source
			}
			continue
		}
		idxByPair[pair] = len(edges)
		edges = append(edges, graphEdgeDTO{
			From:        e.from,
			To:          e.to,
			EdgeSource:  e.source,
			EdgeSources: appendUniqueLineageSource(nil, e.source),
		})
	}
	return edges
}

// dedupeColumnEdges merges parallel column edges per (from, fromCol, to, toCol).
func dedupeColumnEdges(rows []sqlcdb.ListLineageColumnEdgesInGraphRow, caseInsensitiveKey bool, allSources map[string]struct{}) []graphColumnEdgeDTO {
	colEdges := make([]graphColumnEdgeDTO, 0)
	idxByKey := map[string]int{}
	for _, e := range rows {
		from := uuid.UUID(e.FromAssetID.Bytes).String()
		to := uuid.UUID(e.ToAssetID.Bytes).String()
		if e.EdgeSource != "" && allSources != nil {
			allSources[e.EdgeSource] = struct{}{}
		}
		fc, tc := e.FromColumn, e.ToColumn
		if caseInsensitiveKey {
			fc = strings.ToLower(fc)
			tc = strings.ToLower(tc)
		}
		key := from + "::" + fc + ">" + to + "::" + tc
		if idx, ok := idxByKey[key]; ok {
			colEdges[idx].EdgeSources = appendUniqueLineageSource(colEdges[idx].EdgeSources, e.EdgeSource)
			if lineageSourcePriority[e.EdgeSource] > lineageSourcePriority[colEdges[idx].EdgeSource] {
				colEdges[idx].EdgeSource = e.EdgeSource
				colEdges[idx].Transform = e.Transform
			}
			continue
		}
		idxByKey[key] = len(colEdges)
		colEdges = append(colEdges, graphColumnEdgeDTO{
			From:        from,
			FromCol:     e.FromColumn,
			To:          to,
			ToCol:       e.ToColumn,
			Transform:   e.Transform,
			EdgeSource:  e.EdgeSource,
			EdgeSources: appendUniqueLineageSource(nil, e.EdgeSource),
		})
	}
	return colEdges
}

// buildLineageGraph returns the scoped subgraph around the focused asset:
// reachable upstream/downstream nodes (with columns), table edges and column edges.
func (s *Server) buildLineageGraph(
	ctx context.Context,
	focus sqlcdb.GetCatalogAssetRow,
	up []sqlcdb.UpstreamLineageRow,
	down []sqlcdb.DownstreamLineageRow,
	scope catalogScope,
) lineageGraphDTO {
	type nodeAcc struct {
		id         pgtype.UUID
		assetKey   string
		name       string
		assetType  string
		domainID   pgtype.UUID
		domainSlug pgtype.Text
		domainName pgtype.Text
		level      int
	}
	byID := map[string]*nodeAcc{}
	order := make([]string, 0)

	add := func(id pgtype.UUID, assetKey, name, assetType string, domainID pgtype.UUID, domainSlug, domainName pgtype.Text, level int) {
		key := uuid.UUID(id.Bytes).String()
		if existing, ok := byID[key]; ok {
			if level < existing.level {
				existing.level = level
			}
			return
		}
		byID[key] = &nodeAcc{id: id, assetKey: assetKey, name: name, assetType: assetType, domainID: domainID, domainSlug: domainSlug, domainName: domainName, level: level}
		order = append(order, key)
	}

	add(focus.ID, focus.AssetKey, focus.Name, focus.AssetType, focus.DomainID, focus.DomainSlug, focus.DomainName, 0)
	for _, row := range up {
		if scope.allows(row.DomainID) {
			add(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.DomainName, int(row.Level))
		}
	}
	for _, row := range down {
		if scope.allows(row.DomainID) {
			add(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.DomainName, int(row.Level))
		}
	}

	truncated := false
	if len(order) > maxGraphNodes {
		// Keep focus (level 0) then the closest nodes (stable sort preserves insertion order on ties).
		type rank struct {
			key   string
			level int
		}
		ranks := make([]rank, 0, len(order))
		for _, k := range order {
			ranks = append(ranks, rank{k, byID[k].level})
		}
		slices.SortStableFunc(ranks, func(a, b rank) int {
			return cmp.Compare(a.level, b.level)
		})
		order = order[:0]
		for _, r := range ranks[:maxGraphNodes] {
			order = append(order, r.key)
		}
		truncated = true
	}

	ids := make([]pgtype.UUID, 0, len(order))
	nodes := make([]graphNodeDTO, 0, len(order))
	for _, k := range order {
		n := byID[k]
		ids = append(ids, n.id)
		nodes = append(nodes, graphNodeDTO{
			ID:         k,
			AssetKey:   n.assetKey,
			Name:       n.name,
			AssetType:  n.assetType,
			DomainID:   uuidPtrFromPg(n.domainID),
			DomainSlug: nullableText(n.domainSlug),
			DomainName: nullableText(n.domainName),
			Level:      n.level,
			Columns:    []graphColumnDTO{},
		})
	}

	// Attach columns + governance flags per node.
	if len(ids) > 0 {
		idxByID := make(map[string]int, len(nodes))
		for i, n := range nodes {
			idxByID[n.ID] = i
		}
		if flags, ferr := s.pool.Queries.ListAssetFlagsForGraph(ctx, ids); ferr == nil {
			for _, f := range flags {
				idx, ok := idxByID[uuid.UUID(f.ID.Bytes).String()]
				if !ok {
					continue
				}
				nodes[idx].CertificationStatus = f.CertificationStatus
				nodes[idx].HasPii = f.HasPii
				nodes[idx].Platform = f.Platform
				nodes[idx].SourceOrigin = f.SourceOrigin
				nodes[idx].ServiceName = f.ServiceName
				nodes[idx].DatabaseName = f.DatabaseName
				nodes[idx].SchemaName = f.SchemaName
				nodes[idx].IsStub = f.IsStub
				nodes[idx].Tier = nullableText(f.Tier)
			}
		}
		if cols, err := s.pool.Queries.ListCatalogColumnsForAssets(ctx, ids); err == nil {
			for _, c := range cols {
				idx, ok := idxByID[uuid.UUID(c.AssetID.Bytes).String()]
				if !ok {
					continue
				}
				nodes[idx].Columns = append(nodes[idx].Columns, graphColumnDTO{
					Name:     c.Name,
					DataType: nullableText(c.DataType),
				})
			}
		}
	}

	edges := make([]graphEdgeDTO, 0)
	colEdges := make([]graphColumnEdgeDTO, 0)
	allSourcesSet := map[string]struct{}{}
	if len(ids) > 0 {
		if rows, err := s.pool.Queries.ListLineageEdgesAmongAssets(ctx, ids); err == nil {
			raw := make([]rawTableEdge, 0, len(rows))
			for _, e := range rows {
				raw = append(raw, rawTableEdge{
					from:   uuid.UUID(e.SourceAssetID.Bytes).String(),
					to:     uuid.UUID(e.TargetAssetID.Bytes).String(),
					source: e.EdgeSource,
				})
			}
			edges = dedupeTableEdges(raw, allSourcesSet)
		}
		if rows, err := s.pool.Queries.ListLineageColumnEdgesInGraph(ctx, ids); err == nil {
			colEdges = dedupeColumnEdges(rows, false, allSourcesSet)
		}
	}

	meta := &lineageMetaDTO{
		SourcesAvailable:        sortLineageSourceSet(allSourcesSet),
		AccountUsageLatencyNote: "Snowflake ACCOUNT_USAGE views (OBJECT_DEPENDENCIES, QUERY_HISTORY, ACCESS_HISTORY) have typical latency of 45 minutes to 3 hours.",
	}
	return lineageGraphDTO{Nodes: nodes, Edges: edges, ColumnEdges: colEdges, Truncated: truncated, LineageMeta: meta}
}
