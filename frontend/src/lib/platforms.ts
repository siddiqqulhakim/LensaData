export const PLATFORM_LABELS: Record<string, string> = {
  snowflake: 'Snowflake',
  dbt: 'dbt',
  powerbi: 'Power BI',
  power_bi: 'Power BI',
  postgres: 'PostgreSQL',
  postgresql: 'PostgreSQL',
  bigquery: 'BigQuery',
  databricks: 'Databricks',
  spark: 'Spark',
  tableau: 'Tableau',
  looker: 'Looker',
  duckdb: 'DuckDB',
}

export function platformLabel(platform?: string | null): string {
  const key = (platform ?? '').trim().toLowerCase()
  if (!key) return 'Unknown'
  return PLATFORM_LABELS[key] ?? key.charAt(0).toUpperCase() + key.slice(1)
}
