import { useState } from 'react'
import { Badge, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import type { DbtMeta } from '@/components/asset-detail/types'
import { formatBytes, formatCompactNumber } from '@/lib/formatters'
import { formatDateTime, relativeTime } from '@/lib/utils'

function statValue(stats: Record<string, unknown> | undefined, key: string): unknown {
  if (!stats) return undefined
  const entry = stats[key]
  if (entry && typeof entry === 'object' && 'value' in (entry as Record<string, unknown>)) {
    return (entry as Record<string, unknown>).value
  }
  return entry
}

export function ProfileTab({
  profile,
  dbtMeta,
}: {
  profile: {
    isLoading: boolean
    data?: {
      has_profile: boolean
      has_stats?: boolean
      row_count?: number | null
      size_bytes?: number | null
      profiled_at?: string | null
      last_modified?: string | null
      column_stats?: Record<string, unknown>
      catalog_stats?: Record<string, unknown>
      columns?: Array<{ name?: string; data_type?: string; ordinal_position?: number; description?: string }>
    }
  }
  dbtMeta: DbtMeta
}) {
  const [rawOpen, setRawOpen] = useState(false)
  if (profile.isLoading) return <Card><CardContent className="p-6 text-sm text-slate-500">Loading profile…</CardContent></Card>
  const data = profile.data
  if (!data || (!data.has_profile && !data.has_stats && !(data.columns && data.columns.length > 0))) {
    return (
      <Card>
        <CardContent className="rounded-lg p-8 text-center">
          <p className="text-sm font-medium text-slate-600 dark:text-slate-300">No profiling data yet</p>
          <p className="mt-1 text-xs text-slate-500">Row counts, sizes, and column metadata appear after ingesting a dbt catalog.json or a warehouse profile.</p>
        </CardContent>
      </Card>
    )
  }
  const stats = data.catalog_stats ?? (dbtMeta.dbt?.catalog_stats as Record<string, unknown> | undefined)
  const rowCount = data.row_count ?? (typeof statValue(stats, 'row_count') === 'number' ? (statValue(stats, 'row_count') as number) : null)
  const sizeBytes = data.size_bytes ?? (typeof statValue(stats, 'bytes') === 'number' ? (statValue(stats, 'bytes') as number) : null)
  const lastModified = data.last_modified ?? (typeof statValue(stats, 'last_modified') === 'string' ? (statValue(stats, 'last_modified') as string) : null)
  const hasStats = data.has_stats ?? Boolean(stats)
  const columns = (data.columns ?? []).map((c) => ({ name: c.name ?? '', data_type: c.data_type, ordinal_position: c.ordinal_position, description: c.description }))

  const kpi = (label: string, value: string, sub?: string, title?: string) => (
    <Card className="min-w-0">
      <CardHeader className="pb-2">
        <CardTitle className="text-xs font-medium text-slate-500">{label}</CardTitle>
      </CardHeader>
      <CardContent className="min-w-0">
        <div className="truncate text-xl font-bold tabular-nums leading-6 text-slate-900 dark:text-slate-100" title={title ?? value}>{value}</div>
        {sub && <div className="mt-1 truncate text-[11px] text-slate-500" title={sub}>{sub}</div>}
      </CardContent>
    </Card>
  )

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
        {kpi('Row count', formatCompactNumber(rowCount), rowCount != null ? rowCount.toLocaleString() : undefined, rowCount != null ? rowCount.toLocaleString() : undefined)}
        {kpi('Table size', formatBytes(sizeBytes), sizeBytes != null ? `${sizeBytes.toLocaleString()} bytes` : undefined, sizeBytes != null ? `${sizeBytes.toLocaleString()} bytes` : undefined)}
        {kpi('Last modified', lastModified || '—', undefined, lastModified ?? undefined)}
        {kpi('Profiled at', data.profiled_at ? relativeTime(data.profiled_at) : '—', data.profiled_at ? formatDateTime(data.profiled_at) : undefined, data.profiled_at ? formatDateTime(data.profiled_at) : undefined)}
        <Card className="min-w-0">
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-xs font-medium text-slate-500">Status</CardTitle>
          </CardHeader>
          <CardContent className="min-w-0">
            <Badge variant="palette" className={hasStats
              ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300'
              : 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'}>
              {hasStats ? 'Has Stats' : 'No Stats'}
            </Badge>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">Column Stats</CardTitle>
          <span className="text-[11px] text-slate-400">{columns.length} column{columns.length === 1 ? '' : 's'} from catalog.json</span>
        </CardHeader>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">#</th>
                  <th className="px-4 py-2.5 font-medium">Column</th>
                  <th className="px-4 py-2.5 font-medium">Type</th>
                  <th className="px-4 py-2.5 font-medium">Description / Comment</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {columns.length === 0 && (
                  <tr><td colSpan={4} className="px-4 py-8 text-center text-slate-500">No column metadata recorded.</td></tr>
                )}
                {columns.map((c, idx) => (
                  <tr key={c.name}>
                    <td className="px-4 py-2 tabular-nums text-slate-400">{c.ordinal_position ?? idx + 1}</td>
                    <td className="px-4 py-2 font-mono text-xs">{c.name}</td>
                    <td className="px-4 py-2 font-mono text-xs text-slate-500">{c.data_type || '—'}</td>
                    <td className="px-4 py-2 text-xs text-slate-600 dark:text-slate-300">{c.description || '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>

      <div className="rounded-lg border border-slate-200 dark:border-slate-800">
        <button
          type="button"
          onClick={() => setRawOpen((o) => !o)}
          aria-expanded={rawOpen}
          className="flex w-full items-center justify-between px-4 py-2.5 text-left text-xs font-semibold text-slate-600 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800/50"
        >
          <span>Raw catalog stats JSON</span>
          <span className="text-slate-400">{rawOpen ? '−' : '+'}</span>
        </button>
        {rawOpen && (
          <pre className="max-h-72 overflow-auto border-t border-slate-200 bg-slate-50 p-3 font-mono text-[11px] leading-relaxed dark:border-slate-800 dark:bg-slate-950">
            {JSON.stringify(data.catalog_stats ?? data.column_stats ?? {}, null, 2)}
          </pre>
        )}
      </div>
    </div>
  )
}
