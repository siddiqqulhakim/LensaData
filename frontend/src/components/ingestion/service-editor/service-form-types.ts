import type { Service } from '@/api/client'

export type ServiceFormState = {
  platform: 'snowflake' | 'dbt' | 'powerbi'
  name: string
  display_name: string
  description: string
  target_service_id: string
  is_enabled: boolean
  // Snowflake fields
  account: string
  username: string
  role: string
  warehouse: string
  auth_type: 'password' | 'key_pair'
  password: string
  private_key: string
  private_key_passphrase: string
  private_key_file_name: string
  databases_include: string
  schemas_exclude: string
  tables_exclude: string
  include_views: boolean
  include_ddl: boolean
  include_constraints: boolean
  include_object_tags: boolean
  include_semantic_views: boolean
  include_policies: boolean
  include_grants: boolean
  include_sample_data: boolean
  sample_rows: string
  sample_include_views: boolean
  sample_max_assets: string
  sample_skip_pii_columns: boolean
  sample_timeout_seconds: string
  include_sample_queries: boolean
  sample_queries_per_asset: string
  include_dq_scores: boolean
  dq_score_table: string
  include_marketplace_listings: boolean
  include_org_usage_listings: boolean
  fallback_tag_data_product: boolean
  include_query_history: boolean
  include_access_history: boolean
  include_get_lineage: boolean
  include_get_lineage_column: boolean
  get_lineage_max_distance: string
  query_history_lookback_hours: string
  query_history_limit: string
  query_history_incremental: boolean
  query_history_include_copy_unload: boolean
  // Power BI fields
  use_env_credentials: boolean
  tenant_id: string
  client_id: string
  client_secret: string
  api_mode: 'auto' | 'scanner' | 'workspace'
  workspaces_include: string
  workspaces_exclude: string
  exclude_personal_workspaces: boolean
  include_datasets: boolean
  include_reports: boolean
  include_dashboards: boolean
  include_dataflows: boolean
  include_lineage: boolean
  include_expressions: boolean
}

export const emptyForm: ServiceFormState = {
  platform: 'snowflake',
  name: '',
  display_name: '',
  description: '',
  target_service_id: '',
  is_enabled: true,
  account: '',
  username: '',
  role: '',
  warehouse: '',
  auth_type: 'password',
  password: '',
  private_key: '',
  private_key_passphrase: '',
  private_key_file_name: '',
  databases_include: '',
  schemas_exclude: 'INFORMATION_SCHEMA',
  tables_exclude: '',
  include_views: true,
  include_ddl: true,
  include_constraints: true,
  include_object_tags: true,
  include_semantic_views: true,
  include_policies: true,
  include_grants: true,
  include_sample_data: false,
  sample_rows: '10',
  sample_include_views: false,
  sample_max_assets: '100',
  sample_skip_pii_columns: true,
  sample_timeout_seconds: '15',
  include_sample_queries: true,
  sample_queries_per_asset: '5',
  include_dq_scores: false,
  dq_score_table: '',
  include_marketplace_listings: true,
  include_org_usage_listings: true,
  fallback_tag_data_product: false,
  include_query_history: false,
  include_access_history: false,
  include_get_lineage: false,
  include_get_lineage_column: false,
  get_lineage_max_distance: '10',
  query_history_lookback_hours: '24',
  query_history_limit: '1000',
  query_history_incremental: false,
  query_history_include_copy_unload: false,
  // Power BI defaults
  use_env_credentials: false,
  tenant_id: '',
  client_id: '',
  client_secret: '',
  api_mode: 'auto',
  workspaces_include: '',
  workspaces_exclude: '',
  exclude_personal_workspaces: true,
  include_datasets: true,
  include_reports: true,
  include_dashboards: true,
  include_dataflows: true,
  include_lineage: true,
  include_expressions: true,
}

export function formFromService(s: Service): ServiceFormState {
  const cfg = (s.connection_config ?? {}) as Record<string, unknown>
  const str = (k: string) => (typeof cfg[k] === 'string' ? (cfg[k] as string) : '')
  const list = (k: string) => (Array.isArray(cfg[k]) ? (cfg[k] as unknown[]).map(String).join(', ') : '')
  const bool = (k: string, dflt: boolean) => (typeof cfg[k] === 'boolean' ? (cfg[k] as boolean) : dflt)
  const num = (k: string, dflt: number) =>
    typeof cfg[k] === 'number' || typeof cfg[k] === 'string' ? String(cfg[k]) : String(dflt)
  const rawApiMode = str('api_mode')
  const apiMode: 'auto' | 'scanner' | 'workspace' =
    rawApiMode === 'scanner' || rawApiMode === 'workspace' ? rawApiMode : 'auto'
  return {
    ...emptyForm,
    platform: s.platform === 'dbt' ? 'dbt' : s.platform === 'powerbi' ? 'powerbi' : 'snowflake',
    name: s.name,
    display_name: s.display_name,
    description: s.description,
    target_service_id: s.target_service_id ?? '',
    is_enabled: s.is_enabled,
    account: str('account'),
    username: str('username'),
    role: str('role'),
    warehouse: str('warehouse'),
    auth_type: str('auth_type') === 'key_pair' ? 'key_pair' : 'password',
    password: '',
    private_key: '',
    private_key_passphrase: '',
    private_key_file_name: '',
    databases_include: list('databases_include'),
    schemas_exclude: list('schemas_exclude'),
    tables_exclude: list('tables_exclude'),
    include_views: bool('include_views', true),
    include_ddl: bool('include_ddl', true),
    include_constraints: bool('include_constraints', true),
    include_object_tags: bool('include_object_tags', true),
    include_semantic_views: bool('include_semantic_views', true),
    include_policies: bool('include_policies', true),
    include_grants: bool('include_grants', true),
    include_sample_data: bool('include_sample_data', false),
    sample_rows: num('sample_rows', 10),
    sample_include_views: bool('sample_include_views', false),
    sample_max_assets: num('sample_max_assets', 100),
    sample_skip_pii_columns: bool('sample_skip_pii_columns', true),
    sample_timeout_seconds: num('sample_timeout_seconds', 15),
    include_sample_queries: bool('include_sample_queries', true),
    sample_queries_per_asset: num('sample_queries_per_asset', 5),
    include_dq_scores: bool('include_dq_scores', false),
    dq_score_table: str('dq_score_table'),
    include_marketplace_listings: bool('include_marketplace_listings', true),
    include_org_usage_listings: bool('include_org_usage_listings', true),
    fallback_tag_data_product: bool('fallback_tag_data_product', false),
    include_query_history: bool('include_query_history', false),
    include_access_history: bool('include_access_history', false),
    include_get_lineage: bool('include_get_lineage', false),
    include_get_lineage_column: bool('include_get_lineage_column', false),
    get_lineage_max_distance: str('get_lineage_max_distance') || '10',
    query_history_lookback_hours: num('query_history_lookback_hours', 24),
    query_history_limit: num('query_history_limit', 1000),
    query_history_incremental: bool('query_history_incremental', false),
    query_history_include_copy_unload: bool('query_history_include_copy_unload', false),
    // Power BI
    use_env_credentials: bool('use_env_credentials', false),
    tenant_id: str('tenant_id'),
    client_id: str('client_id'),
    client_secret: '',
    api_mode: apiMode,
    workspaces_include: list('workspaces_include'),
    workspaces_exclude: list('workspaces_exclude'),
    exclude_personal_workspaces: bool('exclude_personal_workspaces', true),
    include_datasets: bool('include_datasets', true),
    include_reports: bool('include_reports', true),
    include_dashboards: bool('include_dashboards', true),
    include_dataflows: bool('include_dataflows', true),
    include_lineage: bool('include_lineage', true),
    include_expressions: bool('include_expressions', true),
  }
}

const splitList = (raw: string): string[] =>
  raw
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean)

export function buildConnectionConfig(f: ServiceFormState): Record<string, unknown> {
  if (f.platform === 'dbt') return {}
  if (f.platform === 'powerbi') {
    return {
      use_env_credentials: f.use_env_credentials,
      tenant_id: f.tenant_id.trim(),
      client_id: f.client_id.trim(),
      api_mode: f.api_mode,
      workspaces_include: splitList(f.workspaces_include),
      workspaces_exclude: splitList(f.workspaces_exclude),
      exclude_personal_workspaces: f.exclude_personal_workspaces,
      include_datasets: f.include_datasets,
      include_reports: f.include_reports,
      include_dashboards: f.include_dashboards,
      include_dataflows: f.include_dataflows,
      include_lineage: f.include_lineage,
      include_expressions: f.include_expressions,
    }
  }
  return {
    account: f.account.trim(),
    username: f.username.trim(),
    role: f.role.trim(),
    warehouse: f.warehouse.trim(),
    auth_type: f.auth_type,
    databases_include: splitList(f.databases_include).map((d) => d.toUpperCase()),
    schemas_exclude: splitList(f.schemas_exclude).map((d) => d.toUpperCase()),
    tables_exclude: splitList(f.tables_exclude),
    include_views: f.include_views,
    include_ddl: f.include_ddl,
    include_constraints: f.include_constraints,
    include_object_tags: f.include_object_tags,
    include_semantic_views: f.include_semantic_views,
    include_policies: f.include_policies,
    include_grants: f.include_grants,
    include_sample_data: f.include_sample_data,
    sample_rows: Number(f.sample_rows) || 10,
    sample_include_views: f.sample_include_views,
    sample_max_assets: Number(f.sample_max_assets) || 100,
    sample_skip_pii_columns: f.sample_skip_pii_columns,
    sample_timeout_seconds: Number(f.sample_timeout_seconds) || 15,
    include_sample_queries: f.include_sample_queries,
    sample_queries_per_asset: Number(f.sample_queries_per_asset) || 5,
    include_dq_scores: f.include_dq_scores,
    dq_score_table: f.dq_score_table.trim(),
    include_marketplace_listings: f.include_marketplace_listings,
    include_org_usage_listings: f.include_org_usage_listings,
    fallback_tag_data_product: f.fallback_tag_data_product,
    include_query_history: f.include_query_history,
    include_access_history: f.include_access_history,
    include_get_lineage: f.include_get_lineage,
    include_get_lineage_column: f.include_get_lineage_column,
    get_lineage_max_distance: f.get_lineage_max_distance.trim() || '10',
    query_history_lookback_hours: f.query_history_lookback_hours.trim() || '24',
    query_history_limit: f.query_history_limit.trim() || '1000',
    query_history_incremental: f.query_history_incremental,
    query_history_include_copy_unload: f.query_history_include_copy_unload,
  }
}

/**
 * Credentials are typed/uploaded in the form, sent separately and stored
 * encrypted at rest (never in connection_config, never returned by the API).
 */
export function buildCredentials(f: ServiceFormState): Record<string, string> {
  const creds: Record<string, string> = {}
  if (f.platform === 'powerbi') {
    if (!f.use_env_credentials && f.client_secret.trim()) {
      creds.client_secret = f.client_secret.trim()
    }
    return creds
  }
  if (f.platform !== 'snowflake') return creds
  if (f.auth_type === 'password') {
    if (f.password.trim()) creds.password = f.password.trim()
  } else {
    if (f.private_key.trim()) creds.private_key = f.private_key.trim()
    if (f.private_key_passphrase.trim()) creds.private_key_passphrase = f.private_key_passphrase.trim()
  }
  return creds
}
