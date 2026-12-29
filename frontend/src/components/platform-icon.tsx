import snowflakeLogo from '@/assets/platforms/snowflake.svg'
import dbtLogo from '@/assets/platforms/dbt.svg'
import { Cloud, Database } from 'lucide-react'
import { cn } from '@/lib/utils'

/**
 * Renders the official platform mark (Snowflake / dbt) or a neutral fallback
 * icon for other platforms. Size defaults to 1em of the surrounding text.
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
  const cls = cn('inline-block h-3.5 w-3.5 shrink-0', className)
  if (p === 'snowflake') {
    return <img src={snowflakeLogo} alt={title ?? 'Snowflake'} title={title ?? 'Snowflake'} className={cls} />
  }
  if (p === 'dbt') {
    return <img src={dbtLogo} alt={title ?? 'dbt'} title={title ?? 'dbt'} className={cls} />
  }
  if (p === 'postgres' || p === 'postgresql') {
    return <span title={title ?? 'PostgreSQL'} className="inline-flex shrink-0"><Database aria-label={title ?? 'PostgreSQL'} className={cn(cls, 'text-blue-500')} /></span>
  }
  return <span title={title ?? platform ?? 'Platform'} className="inline-flex shrink-0"><Cloud aria-label={title ?? platform ?? 'Platform'} className={cn(cls, 'text-slate-400')} /></span>
}
