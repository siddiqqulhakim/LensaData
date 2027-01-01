import { Copy } from 'lucide-react'
import type { MarketplaceProductDetail } from '@/api/client'
import { Button, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { SafeMarkdown } from '@/components/safe-markdown'

export function MarketplaceOverviewTab({
  prod,
  onOpenTab,
  onCopySql,
}: {
  prod: MarketplaceProductDetail
  onOpenTab: (tab: 'dictionary' | 'sample-queries') => void
  onCopySql: (sql: string) => void
}) {
  const attrEntries = Object.entries(prod.definition.data_attributes ?? {}).filter(
    ([, v]) => v !== null && v !== undefined && v !== '',
  )

  return (
    <div className="grid gap-4 lg:grid-cols-3">
      <div className="space-y-4 lg:col-span-2">
        <Card>
          <CardHeader className="pb-2"><CardTitle className="text-base">Data Definition</CardTitle></CardHeader>
          <CardContent>
            {prod.definition.description ? (
              <SafeMarkdown content={prod.definition.description} />
            ) : (
              <p className="text-sm italic text-slate-400">No description provided in the Snowflake Listing manifest.</p>
            )}
          </CardContent>
        </Card>
        {prod.definition.business_needs.length > 0 && (
          <Card>
            <CardHeader className="pb-2"><CardTitle className="text-base">Business Needs</CardTitle></CardHeader>
            <CardContent>
              <ul className="list-disc space-y-1.5 pl-5 text-sm text-slate-700 dark:text-slate-300">
                {prod.definition.business_needs.map((b, idx) => <li key={idx}>{b}</li>)}
              </ul>
            </CardContent>
          </Card>
        )}
        {prod.dictionary.length > 0 && (
          <Card>
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
              <CardTitle className="text-base">Data Dictionary ({prod.dictionary.length} objects)</CardTitle>
              <button type="button" onClick={() => onOpenTab('dictionary')} className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                View full dictionary →
              </button>
            </CardHeader>
            <CardContent className="space-y-2">
              {prod.dictionary.slice(0, 6).map((obj) => (
                <div key={obj.asset_fqn} className="flex items-center justify-between rounded-md border border-slate-100 px-3 py-2 text-xs dark:border-slate-800">
                  <div className="min-w-0">
                    <div className="truncate font-mono font-medium">{obj.asset_name}</div>
                    <div className="truncate font-mono text-[10px] text-slate-400">{obj.asset_fqn}</div>
                  </div>
                  <span className="shrink-0 text-[11px] text-slate-500">
                    {obj.columns.length > 0 ? `${obj.columns.length} cols` : 'Listed object'}
                  </span>
                </div>
              ))}
            </CardContent>
          </Card>
        )}
        {prod.sample_queries.length > 0 && (
          <Card>
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
              <CardTitle className="text-base">Quick Start Examples ({prod.sample_queries.length})</CardTitle>
              <button type="button" onClick={() => onOpenTab('sample-queries')} className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                View all queries →
              </button>
            </CardHeader>
            <CardContent className="space-y-3">
              {prod.sample_queries.slice(0, 2).map((sq) => (
                <div key={sq.id} className="space-y-1.5 rounded-lg border border-slate-200 p-3 dark:border-slate-800">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-semibold">{sq.title}</span>
                    <Button variant="outline" size="sm" onClick={() => onCopySql(sq.sql_text)}>
                      <Copy className="h-3 w-3" /> Copy SQL
                    </Button>
                  </div>
                  {sq.description && <p className="text-xs text-slate-500">{sq.description}</p>}
                  <pre className="max-h-40 overflow-auto rounded bg-slate-50 p-2 font-mono text-[11px] text-slate-700 dark:bg-slate-950 dark:text-slate-300">
                    {sq.sql_text}
                  </pre>
                </div>
              ))}
            </CardContent>
          </Card>
        )}
      </div>
      <div className="space-y-4">
        <Card>
          <CardHeader className="pb-2"><CardTitle className="text-sm">Product Snapshot</CardTitle></CardHeader>
          <CardContent className="grid grid-cols-2 gap-3 text-xs">
            <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
              <div className="text-slate-400">DQ Score</div>
              <div className="mt-0.5 text-lg font-bold tabular-nums">
                {prod.dq_metrics.overall_score_pct != null ? `${prod.dq_metrics.overall_score_pct.toFixed(1)}%` : '—'}
              </div>
            </div>
            <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
              <div className="text-slate-400">Member Assets</div>
              <div className="mt-0.5 text-lg font-bold tabular-nums">{prod.assets.length}</div>
            </div>
            <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
              <div className="text-slate-400">Sample Queries</div>
              <div className="mt-0.5 text-lg font-bold tabular-nums">{prod.sample_queries.length}</div>
            </div>
            <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
              <div className="text-slate-400">Lineage Nodes</div>
              <div className="mt-0.5 text-lg font-bold tabular-nums">{prod.lineage_summary.node_count}</div>
            </div>
          </CardContent>
        </Card>
        {attrEntries.length > 0 && (
          <Card>
            <CardHeader className="pb-2"><CardTitle className="text-sm">Data Attributes</CardTitle></CardHeader>
            <CardContent className="space-y-2 text-xs">
              {attrEntries.map(([k, v]) => (
                <div key={k} className="flex items-start justify-between gap-2">
                  <span className="capitalize text-slate-400">{k.replace(/_/g, ' ')}</span>
                  <span className="text-right font-medium text-slate-700 dark:text-slate-200">
                    {typeof v === 'object' ? JSON.stringify(v) : String(v)}
                  </span>
                </div>
              ))}
            </CardContent>
          </Card>
        )}
      </div>
    </div>
  )
}
