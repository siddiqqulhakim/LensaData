import snowflakeLogo from '@/assets/platforms/snowflake.svg'
import dbtLogo from '@/assets/platforms/dbt.svg'
import { BarChart3, Cloud, Database, Flame, Layers } from 'lucide-react'
import { cn } from '@/lib/utils'

const PLATFORM_LABELS: Record<string, string> = {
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

/**
 * Renders the official platform mark (Snowflake / dbt) or a recognizable icon
 * for other analytics/BI platforms (Power BI, PostgreSQL, BigQuery, Databricks, Spark, etc.).
 */
export function PlatformIcon({
  platform,
  className,
  title,
}: {
  platform?: string | null
  className?: string
  title?: string
}) {
  const p = (platform ?? '').trim().toLowerCase()
  const label = title ?? platformLabel(platform)
  const cls = cn('inline-block h-3.5 w-3.5 shrink-0', className)
  if (p === 'snowflake') {
    return <img src={snowflakeLogo} alt={label} title={label} className={cls} />
  }
  if (p === 'dbt') {
    return <img src={dbtLogo} alt={label} title={label} className={cls} />
  }
  if (p === 'powerbi' || p === 'power_bi' || p === 'tableau' || p === 'looker') {
    return <span title={label} className="inline-flex shrink-0"><BarChart3 aria-label={label} className={cn(cls, p.startsWith('power') ? 'text-amber-500' : 'text-indigo-500')} /></span>
  }
  if (p === 'postgres' || p === 'postgresql' || p === 'duckdb') {
    return <span title={label} className="inline-flex shrink-0"><Database aria-label={label} className={cn(cls, 'text-blue-500')} /></span>
  }
  if (p === 'databricks' || p === 'spark') {
    return <span title={label} className="inline-flex shrink-0"><Flame aria-label={label} className={cn(cls, 'text-orange-500')} /></span>
  }
  if (p === 'bigquery') {
    return <span title={label} className="inline-flex shrink-0"><Layers aria-label={label} className={cn(cls, 'text-sky-500')} /></span>
  }
  return <span title={label} className="inline-flex shrink-0"><Cloud aria-label={label} className={cn(cls, 'text-slate-400')} /></span>
}
