package httpapi

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Server) buildMarketplaceLineageGraph(ctx context.Context, memberIDs []pgtype.UUID) lineageGraphDTO {
	if len(memberIDs) == 0 {
		return lineageGraphDTO{Nodes: []graphNodeDTO{}, Edges: []graphEdgeDTO{}, ColumnEdges: []graphColumnEdgeDTO{}, Truncated: false}
	}
	// Collect member assets + 1-hop upstream/downstream neighbor IDs safely.
	idSet := map[string]pgtype.UUID{}
	for _, id := range memberIDs {
		idSet[uuid.UUID(id.Bytes).String()] = id
	}

	// Fetch 1-hop upstream/downstream edges touching any member asset.
	rows, err := s.pool.Query(ctx, `
		SELECT source_asset_id, target_asset_id, edge_source
		FROM lineage_edges
		WHERE source_asset_id = ANY($1::uuid[]) OR target_asset_id = ANY($1::uuid[])
		LIMIT 1000`, memberIDs)
	type scannedEdge struct {
		src, tgt pgtype.UUID
		source   string
	}
	scannedEdges := make([]scannedEdge, 0)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var re scannedEdge
			if serr := rows.Scan(&re.src, &re.tgt, &re.source); serr == nil {
				scannedEdges = append(scannedEdges, re)
				if len(idSet) < maxGraphNodes {
					idSet[uuid.UUID(re.src.Bytes).String()] = re.src
				}
				if len(idSet) < maxGraphNodes {
					idSet[uuid.UUID(re.tgt.Bytes).String()] = re.tgt
				}
			}
		}
	}

	allIDs := make([]pgtype.UUID, 0, len(idSet))
	for _, id := range idSet {
		allIDs = append(allIDs, id)
	}
	memberLookup := map[string]bool{}
	for _, id := range memberIDs {
		memberLookup[uuid.UUID(id.Bytes).String()] = true
	}

	// Load safe node metadata (NEVER ddl/code/grants).
	nodeRows, err := s.pool.Query(ctx, `
		SELECT ca.id, ca.asset_key, ca.name, ca.asset_type, ca.platform,
		       ca.service_name, ca.database_name, ca.schema_name,
		       ca.domain_id, d.slug, d.name, ca.certification_status, ca.tier, ca.source_origin
		FROM catalog_assets ca
		LEFT JOIN domains d ON d.id = ca.domain_id
		WHERE ca.id = ANY($1::uuid[])
		ORDER BY ca.name ASC`, allIDs)
	nodes := make([]graphNodeDTO, 0, len(allIDs))
	nodeIdx := map[string]int{}
	if err == nil {
		defer nodeRows.Close()
		for nodeRows.Next() {
			var (
				id                                                                  pgtype.UUID
				assetKey, name, assetType, platform, svcName, dbName, schName, cert string
				domainID                                                            pgtype.UUID
				domainSlug, domainName, tier                                        pgtype.Text
				srcOrigin                                                           []string
			)
			if serr := nodeRows.Scan(&id, &assetKey, &name, &assetType, &platform, &svcName, &dbName, &schName, &domainID, &domainSlug, &domainName, &cert, &tier, &srcOrigin); serr != nil {
				continue
			}
			idStr := uuid.UUID(id.Bytes).String()
			lvl := 1
			if memberLookup[idStr] {
				lvl = 0
			}
			dto := graphNodeDTO{
				ID:                  idStr,
				AssetKey:            assetKey,
				Name:                name,
				AssetType:           assetType,
				Platform:            platform,
				SourceOrigin:        nonNilStrings(srcOrigin),
				ServiceName:         svcName,
				DatabaseName:        dbName,
				SchemaName:          schName,
				DomainID:            uuidPtrFromPg(domainID),
				DomainSlug:          nullableText(domainSlug),
				DomainName:          nullableText(domainName),
				Level:               lvl,
				Columns:             []graphColumnDTO{},
				CertificationStatus: cert,
				Tier:                nullableText(tier),
			}
			nodeIdx[idStr] = len(nodes)
			nodes = append(nodes, dto)
		}
	}

	// Attach columns (names + data types only).
	if colRows, cerr := s.pool.Queries.ListCatalogColumnsForAssets(ctx, allIDs); cerr == nil {
		for _, c := range colRows {
			if idx, ok := nodeIdx[uuid.UUID(c.AssetID.Bytes).String()]; ok {
				nodes[idx].Columns = append(nodes[idx].Columns, graphColumnDTO{
					Name:     c.Name,
					DataType: nullableText(c.DataType),
				})
			}
		}
	}

	// Deduplicate edges with shared priority-ordered edge_sources[].
	allSourcesSet := map[string]struct{}{}
	visibleEdges := make([]rawTableEdge, 0, len(scannedEdges))
	for _, re := range scannedEdges {
		f := uuid.UUID(re.src.Bytes).String()
		t := uuid.UUID(re.tgt.Bytes).String()
		if _, ok := nodeIdx[f]; !ok {
			continue
		}
		if _, ok := nodeIdx[t]; !ok {
			continue
		}
		visibleEdges = append(visibleEdges, rawTableEdge{from: f, to: t, source: re.source})
	}
	edges := dedupeTableEdges(visibleEdges, allSourcesSet)

	// Column edges among visible nodes.
	colEdges := make([]graphColumnEdgeDTO, 0)
	if ceRows, cerr := s.pool.Queries.ListLineageColumnEdgesInGraph(ctx, allIDs); cerr == nil {
		colEdges = dedupeColumnEdges(ceRows, true, allSourcesSet)
	}

	return lineageGraphDTO{
		Nodes:       nodes,
		Edges:       edges,
		ColumnEdges: colEdges,
		Truncated:   len(idSet) >= maxGraphNodes,
		LineageMeta: &lineageMetaDTO{
			SourcesAvailable:        sortLineageSourceSet(allSourcesSet),
			AccountUsageLatencyNote: "Snowflake ACCOUNT_USAGE lineage sources (OBJECT_DEPENDENCIES, QUERY_HISTORY, ACCESS_HISTORY) typically have 45 minutes to 3 hours of metadata latency.",
		},
	}
}
