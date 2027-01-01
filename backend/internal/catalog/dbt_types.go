package catalog

import "regexp"

var (
	assetKeyRe = regexp.MustCompile(`^[a-z0-9_$-]+(\.[a-z0-9_$-]+){3}$`)
	nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)
)

const (
	maxCodeBytes    = 8192
	maxMessageChars = 500
	defaultDomain   = "default"
	defaultPlatform = "unknown"
)

// DbtFacet is the structured dbt payload carried in metadata.lensadata_dbt.
type DbtFacet struct {
	BatchIndex        int                   `json:"batch_index"`
	BatchTotal        int                   `json:"batch_total"`
	IsFinal           bool                  `json:"is_final"`
	ServiceID         string                `json:"service_id"`
	Assets            []DbtAsset            `json:"assets"`
	Edges             []DbtEdge             `json:"edges"`
	ColumnEdges       []DbtColumnEdge       `json:"column_edges"`
	QualityAssertions []DbtQualityAssertion `json:"quality_assertions"`
}

type DbtQualityAssertion struct {
	AssetKey         string         `json:"asset_key"`
	ColumnName       string         `json:"column_name"`
	AssertionType    string         `json:"assertion_type"`
	Name             string         `json:"name"`
	Config           map[string]any `json:"config"`
	Status           string         `json:"status"`
	LastResult       map[string]any `json:"last_result"`
	LastRunAt        string         `json:"last_run_at"`
	Dimension        string         `json:"dimension"`
	Severity         string         `json:"severity"`
	Blocking         *bool          `json:"blocking"`
	ThresholdPct     *float64       `json:"threshold_pct"`
	Level            string         `json:"level"`
	DbtUniqueID      string         `json:"dbt_unique_id"`
	AttachedNode     string         `json:"attached_node"`
	Alias            string         `json:"alias"`
	OriginalFilePath string         `json:"original_file_path"`
	FailCalc         string         `json:"fail_calc"`
	WarnIf           string         `json:"warn_if"`
	ErrorIf          string         `json:"error_if"`
	WhereClause      string         `json:"where"`
	RawCode          string         `json:"raw_code"`
	CompiledCode     string         `json:"compiled_code"`
	Tags             []string       `json:"tags"`
	Failures         *int           `json:"failures"`
	ExecutionTime    *float64       `json:"execution_time"`
	Message          string         `json:"message"`
	Source           string         `json:"source"`
	Kwargs           map[string]any `json:"kwargs"`
	TestMetadata     map[string]any `json:"test_metadata"`
	Meta             map[string]any `json:"meta"`
	Timing           []any          `json:"timing"`
}

type DbtColumnEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	SourceColumn   string `json:"source_column"`
	TargetAssetKey string `json:"target_asset_key"`
	TargetColumn   string `json:"target_column"`
	Transform      string `json:"transform"`
}

type DbtAsset struct {
	AssetKey        string         `json:"asset_key"`
	Platform        string         `json:"platform"`
	Database        string         `json:"database"`
	Schema          string         `json:"schema"`
	Name            string         `json:"name"`
	AssetType       string         `json:"asset_type"`
	Description     string         `json:"description"`
	DomainSlug      string         `json:"domain_slug"`
	DbtUniqueID     string         `json:"dbt_unique_id"`
	Materialization string         `json:"materialization"`
	PackageName     string         `json:"package_name"`
	Tags            []string       `json:"tags"`
	Meta            map[string]any `json:"meta"`
	OwnerHint       string         `json:"owner_hint"`
	Columns         []DbtColumn    `json:"columns"`
	RunStatus       *DbtRunStatus  `json:"run_status"`
	CatalogStats    map[string]any `json:"catalog_stats"`
	CatalogComment  string         `json:"catalog_comment"`
}

type DbtColumn struct {
	Name            string         `json:"name"`
	OrdinalPosition *int           `json:"ordinal_position"`
	DataType        string         `json:"data_type"`
	Description     string         `json:"description"`
	Tags            []string       `json:"tags"`
	Meta            map[string]any `json:"meta"`
	Constraints     []any          `json:"constraints"`
	Quote           *bool          `json:"quote"`
}

type DbtRunStatus struct {
	Status      string   `json:"status"`
	DurationMs  *float64 `json:"duration_ms"`
	CompletedAt string   `json:"completed_at"`
	Message     string   `json:"message"`
}

type DbtEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	TargetAssetKey string `json:"target_asset_key"`
}

type batchSummary struct {
	Assets   int `json:"assets"`
	Edges    int `json:"edges"`
	DqScores int `json:"dq_scores,omitempty"`
}

type runSummary struct {
	Batches          map[string]batchSummary `json:"batches"`
	BatchTotal       int                     `json:"batch_total"`
	DqScoresUpserted int                     `json:"dq_scores_upserted,omitempty"`
}

// IngestResult counts what was processed in a single batch.
type IngestResult struct {
	AssetsUpserted      int
	EdgesUpserted       int
	ColumnEdgesUpserted int
	AssertionsUpserted  int
	DqScoresUpserted    int
}
