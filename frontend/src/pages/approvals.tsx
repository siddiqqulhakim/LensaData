import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { TriangleAlert } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { Badge, Card, CardContent } from '@/components/ui'
import { approvalStatusBadgeClass, domainBadgeClass, requestTypeLabel } from '@/lib/badges'
import { formatDateTime, relativeTime } from '@/lib/utils'
import { ForbiddenPage } from '@/pages/errors'

type Tab = 'actionable' | 'mine' | 'all'

export default function ApprovalsPage() {
  const [tab, setTab] = useState<Tab>('actionable')
  const list = useQuery({
    queryKey: ['approvals', tab],
    queryFn: () =>
      api.approvals(
        tab === 'actionable'
          ? { actionable_only: true, limit: 100 }
          : tab === 'mine'
            ? { mine: true, limit: 100 }
            : { limit: 100 },
      ),
    retry: false,
  })
  const actionableSummary = useQuery({
    queryKey: ['approvals-actionable-summary'],
    queryFn: () => api.approvals({ actionable_only: true, limit: 1 }),
    retry: false,
  })
  const actionableCount = actionableSummary.data?.total ?? 0

  if (list.isError && list.error instanceof ApiError && list.error.status === 403) return <ForbiddenPage />

  const requests = list.data?.requests ?? []

  return (
    <div className="space-y-5">
      <div>
        <h1 className="text-2xl font-bold tracking-tight">Approvals</h1>
        <p className="text-sm text-slate-500">Two-stage approval workflow: Data Steward → Data Owner.</p>
      </div>

      <div className="inline-flex rounded-full border border-slate-200 bg-slate-100 p-1 dark:border-slate-800 dark:bg-slate-800" role="group">
        {(
          [
            ['actionable', 'Needs My Action'],
            ['mine', 'My Requests'],
            ['all', 'All'],
          ] as [Tab, string][]
        ).map(([id, label]) => (
          <button
            key={id}
            type="button"
            onClick={() => setTab(id)}
            className={`inline-flex h-8 items-center gap-1.5 rounded-full px-4 text-sm font-medium ${
              tab === id ? 'bg-white text-slate-900 shadow-xs dark:bg-slate-900 dark:text-slate-100' : 'text-slate-600 hover:text-slate-900 dark:text-slate-300 dark:hover:text-slate-100'
            }`}
          >
            {label}
            {id === 'actionable' && actionableCount > 0 && (
              <span className="rounded-full bg-emerald-600 px-1.5 py-0.5 text-[10px] font-semibold leading-none text-white">{actionableCount}</span>
            )}
          </button>
        ))}
      </div>

      {list.isError && !(list.error instanceof ApiError && list.error.status === 403) && (
        <Card><CardContent className="flex items-center gap-2 p-4 text-sm text-red-600"><TriangleAlert className="h-4 w-4" />{(list.error as Error).message}</CardContent></Card>
      )}

      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Request</th>
                  <th className="px-4 py-2.5 font-medium">Target</th>
                  <th className="px-4 py-2.5 font-medium">Domain</th>
                  <th className="px-4 py-2.5 font-medium">Requested by</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 font-medium">Created</th>
                </tr>
              </thead>
              <tbody>
                {list.isLoading && [0, 1, 2, 3].map((i) => (
                  <tr key={i} className="animate-pulse border-b border-slate-100 last:border-0 dark:border-slate-800/70">
                    <td className="px-4 py-3"><div className="h-4 w-40 rounded bg-slate-200 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-3 w-30 rounded bg-slate-100 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-5 w-16 rounded-full bg-slate-100 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-3 w-24 rounded bg-slate-100 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-5 w-24 rounded-full bg-slate-100 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-3 w-28 rounded bg-slate-100 dark:bg-slate-800" /></td>
                  </tr>
                ))}
                {!list.isLoading && requests.length === 0 && (
                  <tr>
                    <td colSpan={6} className="px-4 py-12 text-center">
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No approval requests</div>
                      <div className="mt-1 text-xs text-slate-500">Nothing to show in this view.</div>
                    </td>
                  </tr>
                )}
                {requests.map((r) => (
                  <tr key={r.id} className="border-b border-slate-100 last:border-0 hover:bg-slate-50 dark:border-slate-800/70 dark:hover:bg-slate-800/40">
                    <td className="px-4 py-2.5">
                      <Link to={`/approvals/${r.id}`} className="font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                        {requestTypeLabel(r.request_type)}
                      </Link>
                      {(r.current_step ?? 0) > 0 && <div className="text-[11px] text-slate-400">Step {r.current_step} · {r.required_role}</div>}
                    </td>
                    <td className="px-4 py-2.5">{r.target_name || '—'}</td>
                    <td className="px-4 py-2.5"><Badge variant="palette" className={domainBadgeClass(r.domain_slug)}>{r.domain_name || r.domain_slug}</Badge></td>
                    <td className="px-4 py-2.5 text-slate-600 dark:text-slate-300">{r.requested_by_name}</td>
                    <td className="px-4 py-2.5"><Badge variant="palette" className={approvalStatusBadgeClass(r.status)}>{r.status}</Badge></td>
                    <td className="px-4 py-2.5 text-xs text-slate-500" title={formatDateTime(r.created_at)}>{relativeTime(r.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
    </div>
  )
}
