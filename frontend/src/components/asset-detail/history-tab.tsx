import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Clock, Eye } from 'lucide-react'
import { api, type AuditLogEntry } from '@/api/client'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import Modal from '@/components/modal'
import { formatDateTime } from '@/lib/utils'

interface HistoryTabProps {
  assetId: string
}

function formatVal(v: unknown): string {
  if (v === null || v === undefined) return 'null'
  if (typeof v === 'string') return v
  try {
    return JSON.stringify(v)
  } catch {
    return String(v)
  }
}

export function HistoryTab({ assetId }: HistoryTabProps) {
  const [offset, setOffset] = useState(0)
  const limit = 20
  const [selected, setSelected] = useState<AuditLogEntry | null>(null)

  const history = useQuery({
    queryKey: ['asset-audit-history', assetId, limit, offset],
    queryFn: () => api.catalogAssetHistory(assetId, limit, offset),
    enabled: Boolean(assetId),
  })

  const items = history.data?.items ?? []
  const total = history.data?.total ?? 0
  const diffEntries = selected?.diff && typeof selected.diff === 'object'
    ? Object.entries(selected.diff as Record<string, { old?: unknown; new?: unknown }>)
    : []

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between space-y-0">
        <CardTitle className="flex items-center gap-2 text-base">
          <Clock className="h-4 w-4 text-slate-400" />
          Audit History ({total})
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-3">
        {history.isLoading && <p className="py-4 text-sm text-slate-500">Loading change history…</p>}
        {!history.isLoading && items.length === 0 && (
          <p className="py-4 text-sm text-slate-500">No recorded metadata or governance changes for this asset yet.</p>
        )}

        {items.length > 0 && (
          <div className="divide-y divide-slate-100 dark:divide-slate-800">
            {items.map((item) => {
              const diffCount = item.diff ? Object.keys(item.diff).length : 0
              return (
                <div key={item.id} className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs">
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge variant="outline" className="font-mono text-[11px]">{item.action}</Badge>
                      <span className="font-medium text-slate-700 dark:text-slate-200">
                        {item.actor_display_name || item.actor_email || 'System'}
                      </span>
                      {diffCount > 0 && (
                        <span className="text-[11px] text-emerald-600 dark:text-emerald-400">
                          {diffCount} field{diffCount === 1 ? '' : 's'} changed
                        </span>
                      )}
                    </div>
                    <div className="text-[11px] text-slate-500">{formatDateTime(item.created_at)}</div>
                  </div>
                  <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={() => setSelected(item)}>
                    <Eye className="h-3.5 w-3.5" /> Details
                  </Button>
                </div>
              )
            })}
          </div>
        )}

        {total > limit && (
          <div className="flex items-center justify-between pt-2 text-xs text-slate-500">
            <span>Showing {offset + 1}–{Math.min(offset + items.length, total)} of {total}</span>
            <div className="flex gap-2">
              <Button size="sm" variant="outline" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - limit))}>
                Previous
              </Button>
              <Button size="sm" variant="outline" disabled={offset + limit >= total} onClick={() => setOffset(offset + limit)}>
                Next
              </Button>
            </div>
          </div>
        )}
      </CardContent>

      <Modal
        title={selected ? `Change Detail — ${selected.action}` : 'Change Detail'}
        open={Boolean(selected)}
        onClose={() => setSelected(null)}
        maxWidthClass="max-w-2xl"
      >
        {selected && (
          <div className="space-y-3 text-xs">
            <div className="text-slate-500">
              {formatDateTime(selected.created_at)} · {selected.actor_display_name || selected.actor_email || 'System'}
            </div>
            {diffEntries.length > 0 ? (
              <div className="overflow-x-auto rounded-lg border border-slate-200 dark:border-slate-800">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-slate-200 bg-slate-50 text-[11px] text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                    <tr>
                      <th className="px-3 py-1.5">Field</th>
                      <th className="px-3 py-1.5">Before</th>
                      <th className="px-3 py-1.5">After</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                    {diffEntries.map(([field, ch]) => (
                      <tr key={field}>
                        <td className="px-3 py-1.5 font-mono font-medium">{field}</td>
                        <td className="max-w-[220px] break-all bg-rose-50/50 px-3 py-1.5 font-mono text-rose-700 dark:bg-rose-950/20 dark:text-rose-300">{formatVal(ch?.old)}</td>
                        <td className="max-w-[220px] break-all bg-emerald-50/50 px-3 py-1.5 font-mono text-emerald-700 dark:bg-emerald-950/20 dark:text-emerald-300">{formatVal(ch?.new)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <pre className="max-h-64 overflow-auto rounded-md border border-slate-200 bg-slate-50 p-2.5 font-mono text-[11px] dark:border-slate-800 dark:bg-slate-950">
                {JSON.stringify(selected.metadata ?? {}, null, 2)}
              </pre>
            )}
          </div>
        )}
      </Modal>
    </Card>
  )
}
