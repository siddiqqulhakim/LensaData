import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { AlertTriangle, CheckCircle2, GitBranch, RefreshCw, Search, ShieldAlert, ShieldCheck } from 'lucide-react'
import { api, ApiError, type PiiPolicyGapItem } from '@/api/client'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import Modal from '@/components/modal'
import { NAV_PERMS, useHasAnyPermission } from '@/hooks/auth'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { useToast } from '@/hooks/use-toast'
import { domainBadgeClass } from '@/lib/badges'
import { formatDateTime } from '@/lib/utils'
import { ForbiddenPage } from '@/pages/errors'

const GAP_STATUS_BADGE: Record<string, string> = {
  open: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300',
  acknowledged: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300',
  waived: 'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300',
  resolved: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300',
}

export default function PiiGapsPage() {
  const canRead = useHasAnyPermission(NAV_PERMS.piiGaps)
  const canAct = useHasAnyPermission(['admin:manage', 'approvals:decide', 'metadata:write'])
  const toast = useToast()
  const queryClient = useQueryClient()

  const [status, setStatus] = useState('open')
  const [source, setSource] = useState('')
  const [searchInput, setSearchInput] = useState('')
  const q = useDebouncedValue(searchInput.trim(), 300)
  const [offset, setOffset] = useState(0)
  const limit = 25

  const [waiveTarget, setWaiveTarget] = useState<PiiPolicyGapItem | null>(null)
  const [waiveReason, setWaiveReason] = useState('')
  const [waiveUntil, setWaiveUntil] = useState('')

  const summary = useQuery({
    queryKey: ['pii-gaps-summary'],
    queryFn: api.piiGapsSummary,
    enabled: canRead,
  })

  const gaps = useQuery({
    queryKey: ['pii-gaps', status, source, q, limit, offset],
    queryFn: () =>
      api.piiGaps({
        status: status || undefined,
        classification_source: source || undefined,
        q: q || undefined,
        limit,
        offset,
      }),
    enabled: canRead,
  })

  const scan = useMutation({
    mutationFn: api.scanPiiGaps,
    onSuccess: (res) => {
      toast.success(`Scan complete: ${res.opened} opened, ${res.reopened} reopened, ${res.resolved} resolved`)
      void queryClient.invalidateQueries({ queryKey: ['pii-gaps'] })
      void queryClient.invalidateQueries({ queryKey: ['pii-gaps-summary'] })
    },
    onError: (err) => {
      toast.error(err instanceof ApiError ? err.message : String(err))
    },
  })

  const act = useMutation({
    mutationFn: ({ id, action, reason, waived_until }: { id: string; action: 'acknowledge' | 'waive' | 'reopen'; reason?: string; waived_until?: string }) =>
      api.piiGapAction(id, { action, reason, waived_until: waived_until || undefined }),
    onSuccess: () => {
      toast.success('PII gap status updated')
      setWaiveTarget(null)
      setWaiveReason('')
      setWaiveUntil('')
      void queryClient.invalidateQueries({ queryKey: ['pii-gaps'] })
      void queryClient.invalidateQueries({ queryKey: ['pii-gaps-summary'] })
    },
    onError: (err) => {
      toast.error(err instanceof ApiError ? err.message : String(err))
    },
  })

  if (!canRead) return <ForbiddenPage />

  const items = gaps.data?.items ?? []
  const total = gaps.data?.total ?? 0
  const sum = summary.data

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <ShieldAlert className="h-6 w-6 text-rose-600" /> PII Compliance Radar
          </h1>
          <p className="text-sm text-slate-500">
            Detects Snowflake PII/Sensitive columns (manual or lineage-propagated) that lack an active Snowflake Masking Policy.
          </p>
        </div>
        {canAct && (
          <Button onClick={() => scan.mutate()} disabled={scan.isPending}>
            <RefreshCw className={`h-4 w-4 ${scan.isPending ? 'animate-spin' : ''}`} />
            {scan.isPending ? 'Scanning…' : 'Run Compliance Scan'}
          </Button>
        )}
      </div>

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card className={sum && sum.open_total > 0 ? 'border-rose-200 dark:border-rose-900/70' : undefined}>
          <CardHeader className="pb-2">
            <CardTitle className="text-xs font-medium text-slate-500">Open Unmasked PII Columns</CardTitle>
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold tabular-nums text-rose-600 dark:text-rose-400">{sum?.open_total ?? '…'}</div>
            <p className="mt-0.5 text-[11px] text-slate-500">{sum?.acknowledged_total ?? 0} acknowledged</p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="text-xs font-medium text-slate-500">Propagated Leaks (via Lineage)</CardTitle>
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold tabular-nums text-amber-600 dark:text-amber-400">{sum?.open_propagated ?? '…'}</div>
            <p className="mt-0.5 text-[11px] text-slate-500">{sum?.open_manual ?? 0} manual PII gaps</p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="text-xs font-medium text-slate-500">Masking Coverage</CardTitle>
          </CardHeader>
          <CardContent>
            <div className="flex items-center gap-2 text-2xl font-bold tabular-nums text-emerald-600 dark:text-emerald-400">
              <ShieldCheck className="h-5 w-5" />
              {sum ? `${sum.compliance_rate_pct.toFixed(1)}%` : '…'}
            </div>
            <p className="mt-0.5 text-[11px] text-slate-500">{sum?.total_pii_columns ?? 0} total Snowflake PII columns</p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="text-xs font-medium text-slate-500">Active Waivers &amp; Resolved (30d)</CardTitle>
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold tabular-nums">{sum?.waived_total ?? '…'}</div>
            <p className="mt-0.5 text-[11px] text-slate-500">{sum?.resolved_30d ?? 0} resolved in last 30 days</p>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <CardTitle className="text-base">Detected Masking Policy Gaps ({total})</CardTitle>
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-slate-400" />
              <Input
                value={searchInput}
                onChange={(e) => { setSearchInput(e.target.value); setOffset(0) }}
                placeholder="Search table or column…"
                className="h-8 w-52 pl-8 text-xs"
              />
            </div>
            <select
              value={status}
              onChange={(e) => { setStatus(e.target.value); setOffset(0) }}
              className="h-8 rounded-md border border-slate-200 bg-white px-2 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              aria-label="Filter by gap status"
            >
              <option value="">All statuses</option>
              <option value="open">Open</option>
              <option value="acknowledged">Acknowledged</option>
              <option value="waived">Waived</option>
              <option value="resolved">Resolved</option>
            </select>
            <select
              value={source}
              onChange={(e) => { setSource(e.target.value); setOffset(0) }}
              className="h-8 rounded-md border border-slate-200 bg-white px-2 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              aria-label="Filter by classification source"
            >
              <option value="">All origins</option>
              <option value="propagated">Propagated via lineage</option>
              <option value="manual">Manual classification</option>
            </select>
          </div>
        </CardHeader>

        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-y border-slate-200 bg-slate-50 text-[11px] uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2">Asset &amp; Column</th>
                  <th className="px-4 py-2">Classification</th>
                  <th className="px-4 py-2">Origin</th>
                  <th className="px-4 py-2">Domain</th>
                  <th className="px-4 py-2">Status</th>
                  <th className="px-4 py-2">Detected</th>
                  <th className="px-4 py-2 text-right">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {gaps.isLoading && (
                  <tr><td colSpan={7} className="px-4 py-6 text-center text-slate-500">Loading PII gaps…</td></tr>
                )}
                {!gaps.isLoading && items.length === 0 && (
                  <tr>
                    <td colSpan={7} className="px-4 py-8 text-center text-slate-500">
                      <CheckCircle2 className="mx-auto mb-1.5 h-5 w-5 text-emerald-500" />
                      No PII masking policy gaps match the current filters.
                    </td>
                  </tr>
                )}
                {items.map((g) => (
                  <tr key={g.id} className="hover:bg-slate-50/70 dark:hover:bg-slate-900/40">
                    <td className="px-4 py-2.5">
                      <Link
                        to={`/table/${encodeURIComponent(g.asset_fqn)}/security`}
                        className="font-mono text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                      >
                        {g.asset_fqn}
                      </Link>
                      <div className="mt-0.5 flex items-center gap-1.5 font-mono text-[11px] text-slate-600 dark:text-slate-300">
                        <AlertTriangle className="h-3 w-3 text-rose-500" />
                        <span>{g.column_name}</span>
                        <span className="text-slate-400">({g.gap_type.replace(/_/g, ' ')})</span>
                      </div>
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="outline" className="font-mono uppercase">{g.classification_code}</Badge>
                    </td>
                    <td className="px-4 py-2.5">
                      {g.classification_source === 'propagated' ? (
                        <div className="space-y-0.5">
                          <Badge variant="palette" className="border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
                            Propagated
                          </Badge>
                          {g.source_asset_fqn && (
                            <Link
                              to={`/table/${encodeURIComponent(g.source_asset_fqn)}/lineage`}
                              className="block max-w-[200px] truncate font-mono text-[10px] text-slate-500 hover:text-emerald-600 hover:underline"
                              title={`From ${g.source_asset_fqn}`}
                            >
                              from {g.source_asset_fqn}
                            </Link>
                          )}
                        </div>
                      ) : (
                        <Badge variant="outline">Manual</Badge>
                      )}
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={domainBadgeClass(g.domain_slug)}>{g.domain_name}</Badge>
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={GAP_STATUS_BADGE[g.status] ?? GAP_STATUS_BADGE.open}>
                        {g.status}
                      </Badge>
                      {g.waiver_reason && (
                        <div className="mt-0.5 max-w-[180px] truncate text-[10px] text-slate-500" title={g.waiver_reason}>
                          {g.waiver_reason}
                        </div>
                      )}
                      {g.waived_until && (
                        <div className="text-[10px] text-slate-400">until {formatDateTime(g.waived_until)}</div>
                      )}
                    </td>
                    <td className="whitespace-nowrap px-4 py-2.5 text-slate-500">{formatDateTime(g.detected_at)}</td>
                    <td className="px-4 py-2.5 text-right">
                      <div className="inline-flex items-center gap-1">
                        <Link
                          to={`/table/${encodeURIComponent(g.asset_fqn)}/lineage`}
                          className="inline-flex h-7 items-center gap-1 rounded-md border border-slate-200 px-2 text-[11px] font-medium text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                        >
                          <GitBranch className="h-3 w-3" /> Lineage
                        </Link>
                        {canAct && g.status === 'open' && (
                          <Button
                            size="sm"
                            variant="outline"
                            className="h-7 px-2 text-[11px]"
                            disabled={act.isPending}
                            onClick={() => act.mutate({ id: g.id, action: 'acknowledge' })}
                          >
                            Acknowledge
                          </Button>
                        )}
                        {canAct && (g.status === 'open' || g.status === 'acknowledged') && (
                          <Button
                            size="sm"
                            variant="outline"
                            className="h-7 px-2 text-[11px]"
                            disabled={act.isPending}
                            onClick={() => { setWaiveTarget(g); setWaiveReason(''); setWaiveUntil('') }}
                          >
                            Waive
                          </Button>
                        )}
                        {canAct && (g.status === 'waived' || g.status === 'acknowledged') && (
                          <Button
                            size="sm"
                            variant="ghost"
                            className="h-7 px-2 text-[11px]"
                            disabled={act.isPending}
                            onClick={() => act.mutate({ id: g.id, action: 'reopen' })}
                          >
                            Reopen
                          </Button>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {total > limit && (
            <div className="flex items-center justify-between border-t border-slate-100 px-4 py-3 text-xs text-slate-500 dark:border-slate-800">
              <span>Showing {offset + 1}–{Math.min(offset + items.length, total)} of {total}</span>
              <div className="flex gap-2">
                <Button size="sm" variant="outline" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - limit))}>Previous</Button>
                <Button size="sm" variant="outline" disabled={offset + limit >= total} onClick={() => setOffset(offset + limit)}>Next</Button>
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      <Modal
        title={waiveTarget ? `Waive PII Gap — ${waiveTarget.column_name}` : 'Waive PII Gap'}
        open={Boolean(waiveTarget)}
        onClose={() => setWaiveTarget(null)}
      >
        {waiveTarget && (
          <div className="space-y-4 text-xs">
            <p className="text-slate-600 dark:text-slate-300">
              Provide a compliance justification for waiving the missing masking policy on{' '}
              <span className="font-mono font-semibold">{waiveTarget.asset_fqn}.{waiveTarget.column_name}</span>.
            </p>
            <div>
              <label className="mb-1 block font-semibold text-slate-700 dark:text-slate-200">Justification / Reason *</label>
              <Input
                value={waiveReason}
                onChange={(e) => setWaiveReason(e.target.value)}
                placeholder="e.g., Internal restricted schema with role-level access only"
              />
            </div>
            <div>
              <label className="mb-1 block font-semibold text-slate-700 dark:text-slate-200">Expires on (optional — auto-reopens when expired)</label>
              <input
                type="date"
                value={waiveUntil}
                onChange={(e) => setWaiveUntil(e.target.value)}
                className="h-9 w-full rounded-md border border-slate-200 bg-white px-2.5 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              />
            </div>
            <div className="flex justify-end gap-2">
              <Button variant="ghost" onClick={() => setWaiveTarget(null)}>Cancel</Button>
              <Button
                disabled={!waiveReason.trim() || act.isPending}
                onClick={() => act.mutate({ id: waiveTarget.id, action: 'waive', reason: waiveReason.trim(), waived_until: waiveUntil || undefined })}
              >
                Confirm Waiver
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </div>
  )
}
