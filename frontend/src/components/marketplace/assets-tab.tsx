import { Link } from 'react-router-dom'
import { Database } from 'lucide-react'
import type { MarketplaceProductDetail } from '@/api/client'
import { Badge, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { qualityStatusBadgeClass, typeBadgeClass } from '@/lib/badges'

export function MarketplaceAssetsTab({
  assets,
  canAccessCatalog,
}: {
  assets: MarketplaceProductDetail['assets']
  canAccessCatalog: boolean
}) {
  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle className="flex items-center gap-2 text-base">
          <Database className="h-4 w-4 text-emerald-600" /> Member Assets ({assets.length})
        </CardTitle>
      </CardHeader>
      <CardContent className="p-0">
        {assets.length === 0 ? (
          <p className="p-6 text-sm text-slate-500">No resolved member assets linked to this Snowflake Listing.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50 text-[11px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                <tr>
                  <th className="px-4 py-2.5">Asset</th>
                  <th className="px-4 py-2.5">Role</th>
                  <th className="px-4 py-2.5">Type</th>
                  <th className="px-4 py-2.5">Description</th>
                  <th className="px-4 py-2.5 text-right">Rows</th>
                  <th className="px-4 py-2.5">DQ Score</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {assets.map((a) => (
                  <tr key={a.id || a.fqn} className="hover:bg-slate-50/70 dark:hover:bg-slate-800/40">
                    <td className="px-4 py-2.5">
                      {canAccessCatalog && a.id ? (
                        <Link to={`/table/${encodeURIComponent(a.fqn)}/schema`} className="font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                          {a.name}
                        </Link>
                      ) : (
                        <span className="font-medium text-slate-900 dark:text-slate-100">{a.name}</span>
                      )}
                      <div className="font-mono text-[10px] text-slate-400">{a.fqn}</div>
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="outline" className="!text-[10px] capitalize">{a.role}</Badge>
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={`${typeBadgeClass(a.asset_type)} !text-[10px]`}>{a.asset_type}</Badge>
                    </td>
                    <td className="max-w-md px-4 py-2.5 text-slate-600 dark:text-slate-300">{a.description || '—'}</td>
                    <td className="px-4 py-2.5 text-right font-mono tabular-nums">{a.row_count != null ? a.row_count.toLocaleString() : '—'}</td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={`${qualityStatusBadgeClass(a.dq_status)} !text-[10px]`}>
                        {a.dq_score_pct != null ? `${a.dq_score_pct.toFixed(1)}%` : a.dq_status}
                      </Badge>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
