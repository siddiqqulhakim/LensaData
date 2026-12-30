package catalog

const (
	snowflakePlatform = "snowflake"
	snowflakeTagGroup = "snowflake"
)

// SnowflakeFacet is the structured Snowflake metadata payload carried in
// metadata.lensadata_snowflake.
type SnowflakeFacet struct {
	BatchIndex                  int                           `json:"batch_index"`
	BatchTotal                  int                           `json:"batch_total"`
	IsFinal                     bool                          `json:"is_final"`
	Finalize                    bool                          `json:"finalize"`
	PoliciesIncluded            bool                          `json:"policies_included"`
	GrantsIncluded              bool                          `json:"grants_included"`
	ServiceID                   string                        `json:"service_id"`
	Service                     string                        `json:"service_name"`
	Scope                       SnowflakeScope                `json:"scope"`
	Assets                      []SnowflakeAsset              `json:"assets"`
	Edges                       []SnowflakeEdge               `json:"edges"`
	ColumnEdges                 []SnowflakeColumnEdge         `json:"column_edges"`
	DqScores                    []SnowflakeDqScore            `json:"dq_scores"`
	MarketplaceListingsIncluded bool                          `json:"marketplace_listings_included"`
	MarketplaceListings         []SnowflakeMarketplaceListing `json:"marketplace_listings"`
	Warnings                    []string                      `json:"warnings"`
}

// SnowflakeEdge is one table-level lineage edge from Snowflake DDL or OBJECT_DEPENDENCIES.
type SnowflakeEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	TargetAssetKey string `json:"target_asset_key"`
	EdgeSource     string `json:"edge_source"`
}

// SnowflakeColumnEdge is one column-level lineage edge from Snowflake DDL (sqlglot).
type SnowflakeColumnEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	SourceColumn   string `json:"source_column"`
	TargetAssetKey string `json:"target_asset_key"`
	TargetColumn   string `json:"target_column"`
	Transform      string `json:"transform"`
	EdgeSource     string `json:"edge_source"`
}

// SnowflakeScope limits stale detection to the ingested databases/schemas.
type SnowflakeScope struct {
	Databases    []string `json:"databases"`
	Schemas      []string `json:"schemas"`
	IncludeViews bool     `json:"include_views"`
}

// SnowflakeAsset is one Snowflake table/view/semantic_view object with physical metadata.
type SnowflakeAsset struct {
	AssetKey              string                 `json:"asset_key"`
	Database              string                 `json:"database"`
	Schema                string                 `json:"schema"`
	Name                  string                 `json:"name"`
	TableType             string                 `json:"table_type"`
	AssetType             string                 `json:"asset_type"`
	Description           string                 `json:"description"`
	RowCount              *int64                 `json:"row_count"`
	SizeBytes             *int64                 `json:"bytes"`
	CreatedAt             string                 `json:"created_at"`
	LastAlteredAt         string                 `json:"last_altered_at"`
	DDL                   string                 `json:"ddl"`
	Columns               []SnowflakeColumn      `json:"columns"`
	ObjectTags            []SnowflakeTagValue    `json:"object_tags"`
	Owner                 string                 `json:"owner"`
	SnowflakeOwnerRole    string                 `json:"snowflake_owner_role"`
	IsSecure              bool                   `json:"is_secure"`
	SemanticView          *SnowflakeSemanticView `json:"semantic_view,omitempty"`
	Policies              []SnowflakePolicyRef   `json:"policies"`
	Grants                []SnowflakeGrant       `json:"grants"`
	PoliciesIncluded      bool                   `json:"policies_included"`
	GrantsIncluded        bool                   `json:"grants_included"`
	SecurityOnly          bool                   `json:"security_only"`
	SampleData            *SnowflakeSampleData   `json:"sample_data,omitempty"`
	SampleQueries         []SnowflakeSampleQuery `json:"sample_queries"`
	SampleDataIncluded    bool                   `json:"sample_data_included"`
	SampleQueriesIncluded bool                   `json:"sample_queries_included"`
	ClusteringKey         string                 `json:"clustering_key"`
	RetentionTime         *int64                 `json:"retention_time"`
	Comment               string                 `json:"comment"`
}

// SnowflakeSampleData carries sampled preview rows and redaction metadata for one asset.
type SnowflakeSampleData struct {
	Columns         []map[string]any `json:"columns"`
	Rows            []map[string]any `json:"rows"`
	RowLimit        int              `json:"row_limit"`
	RowCountSampled int              `json:"row_count_sampled"`
	RedactedColumns []string         `json:"redacted_columns"`
	Warnings        []string         `json:"warnings"`
	SampledAt       string           `json:"sampled_at"`
}

// SnowflakeSampleQuery carries one auto-extracted or starter sample query for an asset.
type SnowflakeSampleQuery struct {
	Title          string `json:"title"`
	Description    string `json:"description"`
	SQLText        string `json:"sql_text"`
	Language       string `json:"language"`
	Source         string `json:"source"`
	ExecutionCount int    `json:"execution_count"`
	AvgDurationMs  *int   `json:"avg_duration_ms"`
	LastExecutedAt string `json:"last_executed_at"`
}

// SnowflakeSemanticView holds structured metadata for Snowflake SEMANTIC VIEW objects.
type SnowflakeSemanticView struct {
	LogicalTables []map[string]any `json:"logical_tables"`
	Dimensions    []map[string]any `json:"dimensions"`
	Facts         []map[string]any `json:"facts"`
	Metrics       []map[string]any `json:"metrics"`
	Relationships []map[string]any `json:"relationships"`
	SourceTables  []string         `json:"source_tables"`
}

// SnowflakePolicyRef is one Snowflake policy applied to an asset or column.
type SnowflakePolicyRef struct {
	PolicyName        string   `json:"policy_name"`
	PolicyDB          string   `json:"policy_db"`
	PolicySchema      string   `json:"policy_schema"`
	PolicyFQN         string   `json:"policy_fqn"`
	PolicyKind        string   `json:"policy_kind"`
	RefColumnName     string   `json:"ref_column_name"`
	RefArgColumnNames []string `json:"ref_arg_column_names"`
	TagDB             string   `json:"tag_db"`
	TagSchema         string   `json:"tag_schema"`
	TagName           string   `json:"tag_name"`
	TagValue          string   `json:"tag_value"`
	PolicyStatus      string   `json:"policy_status"`
	BodyExcerpt       string   `json:"body_excerpt"`
}

// SnowflakeGrant is one privilege grant on a Snowflake object.
type SnowflakeGrant struct {
	GranteeName string `json:"grantee_name"`
	GranteeType string `json:"grantee_type"`
	Privilege   string `json:"privilege"`
	GrantOption bool   `json:"grant_option"`
	GrantedBy   string `json:"granted_by"`
}

// SnowflakeColumn carries physical column metadata from INFORMATION_SCHEMA.COLUMNS.
type SnowflakeColumn struct {
	Name            string         `json:"name"`
	OrdinalPosition *int           `json:"ordinal_position"`
	DataType        string         `json:"data_type"`
	IsNullable      *bool          `json:"is_nullable"`
	DefaultValue    string         `json:"default_value"`
	Comment         string         `json:"comment"`
	IsPrimaryKey    bool           `json:"is_primary_key"`
	IsForeignKey    bool           `json:"is_foreign_key"`
	ForeignKeyRef   *FKeyRef       `json:"foreign_key_ref"`
	IsMasked        bool           `json:"is_masked"`
	Meta            map[string]any `json:"meta"`
}

// FKeyRef is the referenced table/column for a foreign key.
type FKeyRef struct {
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	Column   string `json:"column"`
}

// SnowflakeTagValue is one Snowflake object tag reference.
type SnowflakeTagValue struct {
	TagName    string `json:"tag_name"`
	TagValue   string `json:"tag_value"`
	Level      string `json:"level"`
	ColumnName string `json:"column_name"`
}

// SnowflakeIngestResult counts what a Snowflake batch changed and reports stale marks.
type SnowflakeIngestResult struct {
	AssetsUpserted              int
	AssetsEnriched              int
	AssetsStale                 int
	ColumnsUpserted             int
	TagsUpserted                int
	PoliciesUpserted            int
	GrantsUpserted              int
	SampledAssets               int
	SampleQueriesUpserted       int
	DqScoresUpserted            int
	MarketplaceListingsUpserted int
	EdgesUpserted               int
	ColumnEdgesUpserted         int
	Warnings                    []string
}
