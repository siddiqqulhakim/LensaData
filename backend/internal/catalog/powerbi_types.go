package catalog

const (
	powerbiPlatform = "powerbi"
	powerbiTagGroup = "powerbi"
)

// PowerbiFacet is the structured Power BI metadata payload carried in
// metadata.lensadata_powerbi.
type PowerbiFacet struct {
	BatchIndex  int                 `json:"batch_index"`
	BatchTotal  int                 `json:"batch_total"`
	IsFinal     bool                `json:"is_final"`
	Finalize    bool                `json:"finalize"`
	ServiceID   string              `json:"service_id"`
	Service     string              `json:"service_name"`
	Scope       PowerbiScope        `json:"scope"`
	Assets      []PowerbiAsset      `json:"assets"`
	Edges       []PowerbiEdge       `json:"edges"`
	ColumnEdges []PowerbiColumnEdge `json:"column_edges"`
	Warnings    []string            `json:"warnings"`
}

// PowerbiScope limits stale detection to the ingested workspaces.
type PowerbiScope struct {
	Workspaces []string `json:"workspaces"`
}

// PowerbiColumn carries a semantic model column or DAX measure.
type PowerbiColumn struct {
	Name            string         `json:"name"`
	OrdinalPosition *int           `json:"ordinal_position"`
	DataType        string         `json:"data_type"`
	Description     string         `json:"description"`
	Meta            map[string]any `json:"meta"`
}

// PowerbiAsset is one Power BI dataset (semantic model), report, dashboard, or dataflow.
type PowerbiAsset struct {
	AssetKey         string          `json:"asset_key"`
	WorkspaceID      string          `json:"workspace_id"`
	WorkspaceName    string          `json:"workspace_name"`
	WorkspaceSlug    string          `json:"workspace_slug"`
	Schema           string          `json:"schema"`
	Name             string          `json:"name"`
	DisplayName      string          `json:"display_name"`
	ObjectID         string          `json:"object_id"`
	AssetType        string          `json:"asset_type"`
	Description      string          `json:"description"`
	WebURL           string          `json:"web_url"`
	Endorsement      string          `json:"endorsement"`
	SensitivityLabel string          `json:"sensitivity_label"`
	ConfiguredBy     string          `json:"configured_by"`
	CreatedAt        string          `json:"created_at"`
	ModifiedAt       string          `json:"modified_at"`
	DDL              string          `json:"ddl"`
	Columns          []PowerbiColumn `json:"columns"`
	Tags             []string        `json:"tags"`
	Meta             map[string]any  `json:"meta"`
}

// PowerbiEdge is one asset-level lineage edge from Power BI (internal BI lineage or upstream warehouse datasource).
type PowerbiEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	TargetAssetKey string `json:"target_asset_key"`
	SourcePlatform string `json:"source_platform"`
	EdgeSource     string `json:"edge_source"`
}

// PowerbiColumnEdge is one optional column-level lineage edge from Power BI.
type PowerbiColumnEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	SourceColumn   string `json:"source_column"`
	TargetAssetKey string `json:"target_asset_key"`
	TargetColumn   string `json:"target_column"`
	Transform      string `json:"transform"`
	EdgeSource     string `json:"edge_source"`
}

// PowerbiIngestResult counts what a Power BI batch changed and reports stale marks.
type PowerbiIngestResult struct {
	AssetsUpserted      int
	ColumnsUpserted     int
	TagsUpserted        int
	EdgesUpserted       int
	ColumnEdgesUpserted int
	AssetsStale         int
	Warnings            []string
}
