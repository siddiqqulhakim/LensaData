import { BarChart3 } from 'lucide-react'
import type { MarketplaceProductDetail } from '@/api/client'
import { Badge, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { qualityStatusBadgeClass, sourceOriginBadgeClass } from '@/lib/badges'
import { formatDateTime } from '@/lib/utils'

export function MarketplaceDqMetricsTab({
  dqMetrics,
}: {
  dqMetrics: MarketplaceProductDetail['dq_metrics']
}) {
  return (
    <div className="space-y-4">
      <div className="grid gap-3 sm:grid-cols-3">
        <Card>
          <CardContent className="p-4">
            <div className="text-xs text-slate-500">Overall Product DQ Score</div>
            <div className="mt-1 text-2xl font-bold tabular-nums">
              {dqMetrics.overall_score_pct != null ? `${dqMetrics.overall_score_pct.toFixed(1)}%` : '—'}
            </div>
            <div className="mt-1">
              <Badge variant="palette" className={qualityStatusBadgeClass(dqMetrics.status)}>{dqMetrics.status}</Badge>
            </div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="p-4">
            <div className="text-xs text-slate-500">Dimensions Measured</div>
            <div className="mt-1 text-2xl font-bold tabular-nums">{dqMetrics.by_dimension.length}</div>
            <div className="mt-1 text-[11px] text-slate-400">From materialized DQ_CURRENT_SCORE</div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="p-4">
            <div className="text-xs text-slate-500">Last Computed</div>
            <div className="mt-1 text-sm font-semibold">
              {dqMetrics.computed_at ? formatDateTime(dqMetrics.computed_at) : '—'}
            </div>
            <div className="mt-1 text-[11px] text-slate-400">{dqMetrics.by_asset.length} scored assets</div>
          </CardContent>
        </Card>
      </div>

      {dqMetrics.by_dimension.length > 0 && (
        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="flex items-center gap-2 text-sm">
              <BarChart3 className="h-4 w-4 text-emerald-600" /> Score by Dimension
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-wrap gap-2">
            {dqMetrics.by_dimension.map((d) => (
              <div key={d.dimension} className="inline-flex items-center gap-2 rounded-lg border border-slate-200 px-3 py-2 text-xs dark:border-slate-800">
                <span className="font-medium capitalize">{d.dimension}</span>
                <span className="font-mono font-bold tabular-nums">{d.score_pct != null ? `${d.score_pct.toFixed(1)}%` : '—'}</span>
                <Badge variant="palette" className={`${qualityStatusBadgeClass(d.status)} !text-[10px]`}>{d.status}</Badge>
                <span className="text-[11px] text-slate-400">({d.tests_passed}/{d.tests_total})</span>
              </div>
            ))}
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader className="pb-2"><CardTitle className="text-sm">Score by Member Asset</CardTitle></CardHeader>
        <CardContent className="p-0">
          {dqMetrics.by_asset.length === 0 ? (
            <p className="p-6 text-sm text-slate-500">No DQ_CURRENT_SCORE entries recorded for member assets yet.</p>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-200 bg-slate-50 text-[11px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                  <tr>
                    <th className="px-4 py-2">Asset</th>
                    <th className="px-4 py-2 text-right">Score %</th>
                    <th className="px-4 py-2">Status</th>
                    <th className="px-4 py-2 text-right">Passed / Total</th>
                    <th className="px-4 py-2">Source</th>
                    <th className="px-4 py-2">Computed At</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                  {dqMetrics.by_asset.map((a) => (
                    <tr key={a.asset_id}>
                      <td className="px-4 py-2 font-medium">{a.asset_name}</td>
                      <td className="px-4 py-2 text-right font-mono font-semibold tabular-nums">
                        {a.score_pct != null ? `${a.score_pct.toFixed(1)}%` : '—'}
                      </td>
                      <td className="px-4 py-2">
                        <Badge variant="palette" className={qualityStatusBadgeClass(a.status)}>{a.status}</Badge>
                      </td>
                      <td className="px-4 py-2 text-right font-mono tabular-nums">{a.tests_passed} / {a.tests_total}</td>
                      <td className="px-4 py-2">
                        <Badge variant="palette" className={sourceOriginBadgeClass(a.source_system)}>{a.source_system}</Badge>
                      </td>
                      <td className="px-4 py-2 text-slate-500">{formatDateTime(a.computed_at)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
