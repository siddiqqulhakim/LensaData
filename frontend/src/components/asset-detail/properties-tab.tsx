import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import type { DbtMeta } from '@/components/asset-detail/types'
import { formatDateTime } from '@/lib/utils'

function propEntries(obj: Record<string, unknown> | undefined): Array<[string, unknown]> {
  if (!obj) return []
  return Object.entries(obj).filter(
    ([, v]) =>
      v !== null &&
      v !== undefined &&
      v !== '' &&
      !(Array.isArray(v) && v.length === 0) &&
      !(typeof v === 'object' && !Array.isArray(v) && Object.keys(v as object).length === 0),
  )
}

function PropGroup({ title, entries }: { title: string; entries: Array<[string, unknown]> }) {
  if (entries.length === 0) return null
  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">{title}</CardTitle>
      </CardHeader>
      <CardContent className="grid grid-cols-1 gap-x-6 gap-y-2.5 sm:grid-cols-2 lg:grid-cols-3">
        {entries.map(([k, v]) => (
          <div key={k} className="min-w-0">
            <div className="text-[11px] uppercase tracking-wide text-slate-400">{k}</div>
            <div className="break-words text-xs text-slate-700 dark:text-slate-300">
              {k === 'web_url' && typeof v === 'string' && v.startsWith('https://') ? (
                <a
                  href={v}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-emerald-700 underline hover:text-emerald-800 dark:text-emerald-400 dark:hover:text-emerald-300"
                >
                  {v}
                </a>
              ) : typeof v === 'object' ? (
                <code className="break-all font-mono">{JSON.stringify(v)}</code>
              ) : (
                String(v)
              )}
            </div>
          </div>
        ))}
      </CardContent>
    </Card>
  )
}

export function PropertiesTab({
  asset,
  dbtMeta,
}: {
  asset: {
    platform: string
    database_name?: string
    schema_name?: string
    name: string
    materialization?: string | null
    meta?: Record<string, unknown>
    latest_run_status?: string | null
    latest_run_at?: string | null
    latest_run_duration_ms?: number | null
    dbt_unique_id?: string | null
    package_name?: string | null
    description?: string
    tags?: string[]
    asset_type: string
  }
  dbtMeta: DbtMeta
}) {
  const dbt = dbtMeta.dbt ?? {}
  const powerbiMeta =
    typeof dbtMeta.powerbi === 'object' && dbtMeta.powerbi !== null
      ? (dbtMeta.powerbi as Record<string, unknown>)
      : undefined
  const powerbiEntries = propEntries(powerbiMeta)
  const customMeta: Array<[string, unknown]> = []
  const customKeys = ['data_product', 'data_domain', 'data_owner', 'source_system', 'dq_filter']
  const rawMeta = (
    typeof dbt.meta === 'object' && dbt.meta
      ? dbt.meta
      : typeof dbtMeta.raw_meta === 'object' && dbtMeta.raw_meta
        ? (dbtMeta.raw_meta as Record<string, unknown>)
        : {}
  ) as Record<string, unknown>
  for (const k of customKeys) {
    if (rawMeta[k] !== undefined && rawMeta[k] !== null && rawMeta[k] !== '') customMeta.push([k, rawMeta[k]])
  }
  for (const [k, v] of propEntries(rawMeta)) {
    if (!customKeys.includes(k)) customMeta.push([k, v])
  }
  const configEntries = propEntries(dbt.config)
  const fileEntries: Array<[string, unknown]> = []
  for (const key of ['original_file_path', 'patch_path', 'relation_name', 'fqn', 'checksum', 'refs', 'sources', 'uid'] as const) {
    if (dbt[key] !== undefined && dbt[key] !== null && dbt[key] !== '' && !(Array.isArray(dbt[key]) && (dbt[key] as unknown[]).length === 0)) {
      fileEntries.push([key, dbt[key]])
    }
  }
  const projectEntries = propEntries(dbt.project)
  const coreEntries: Array<[string, unknown]> = (
    [
      ['asset_type', asset.asset_type],
      ['platform', asset.platform],
      ['database', asset.database_name ?? ''],
      ['schema', asset.schema_name ?? ''],
      ['name', asset.name],
      ['materialization', asset.materialization ?? ''],
      ['dbt_unique_id', asset.dbt_unique_id ?? ''],
      ['package_name', asset.package_name ?? ''],
      ['latest_run_status', asset.latest_run_status ?? ''],
      ['latest_run_at', asset.latest_run_at ? formatDateTime(asset.latest_run_at) : ''],
      ['latest_run_duration_ms', asset.latest_run_duration_ms ?? ''],
    ] as Array<[string, unknown]>
  ).filter(([, v]) => v !== '' && v !== null && v !== undefined)

  return (
    <div className="space-y-4">
      <PropGroup title="Model" entries={coreEntries} />
      <PropGroup title="Power BI" entries={powerbiEntries} />
      <PropGroup title="dbt config" entries={configEntries} />
      <PropGroup title="Custom meta (data product, domain, owner, source system, dq filter)" entries={customMeta} />
      <PropGroup title="File & project info" entries={[...fileEntries, ...projectEntries]} />
    </div>
  )
}
