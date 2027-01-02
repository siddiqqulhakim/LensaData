import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Download, Eye, Filter, RefreshCw, Search, X } from 'lucide-react'
import { api, type AuditLogEntry } from '@/api/client'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import Modal from '@/components/modal'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { formatDateTime } from '@/lib/utils'

const AUDIT_CATEGORY_BADGE: Record<string, string> = {
  auth: 'bg-sky-50 text-sky-700 border-sky-200 dark:bg-sky-950/40 dark:text-sky-300 dark:border-sky-800',
  ingestion: 'bg-violet-50 text-violet-700 border-violet-200 dark:bg-violet-950/40 dark:text-violet-300 dark:border-violet-800',
  governance: 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800',
  admin: 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-950/40 dark:text-emerald-300 dark:border-emerald-800',
}

const STATUS_BADGE: Record<string, string> = {
  success: 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-950/40 dark:text-emerald-300 dark:border-emerald-800',
  denied: 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800',
  failed: 'bg-rose-50 text-rose-700 border-rose-200 dark:bg-rose-950/40 dark:text-rose-300 dark:border-rose-800',
}

function auditCategory(action: string): keyof typeof AUDIT_CATEGORY_BADGE {
  if (action.startsWith('auth.')) return 'auth'
  if (action.startsWith('ingestion.') || action.startsWith('job.') || action.startsWith('service.') || action.startsWith('run.')) return 'ingestion'
  if (
    action.startsWith('glossary.') ||
    action.startsWith('governance.') ||
    action.startsWith('approval.') ||
    action.startsWith('classification.') ||
    action.startsWith('asset.') ||
    action.startsWith('tag') ||
    action.startsWith('quality.') ||
    action.startsWith('documentation.')
  ) {
    return 'governance'
  }
  return 'admin'
}

function resourceLink(entry: AuditLogEntry): string | null {
  if (!entry.resource_id) return null
  if (entry.resource_type === 'approval_request') return `/approvals/${entry.resource_id}`
  if (entry.resource_type === 'glossary_term') return `/glossary/${entry.resource_id}`
  return null
}

function formatDiffValue(v: unknown): string {
  if (v === null || v === undefined) return 'null'
  if (typeof v === 'string') return v
  try {
    return JSON.stringify(v)
  } catch {
    return String(v)
  }
}

export function AuditLogsTab() {
  const [searchInput, setSearchInput] = useState('')
  const q = useDebouncedValue(searchInput.trim(), 300)
  const [action, setAction] = useState('')
  const [resourceType, setResourceType] = useState('')
  const [status, setStatus] = useState('')
  const [actorEmail, setActorEmail] = useState('')
  const actorEmailDebounced = useDebouncedValue(actorEmail.trim(), 300)
  const [fromDate, setFromDate] = useState('')
  const [toDate, setToDate] = useState('')
  const [offset, setOffset] = useState(0)
  const limit = 25
  const [selected, setSelected] = useState<AuditLogEntry | null>(null)
  const [detailTab, setDetailTab] = useState<'diff' | 'before_after' | 'raw'>('diff')

  const filterParams = {
    q: q || undefined,
    action: action || undefined,
    resource_type: resourceType || undefined,
    status: status || undefined,
    actor_email: actorEmailDebounced || undefined,
    from: fromDate || undefined,
    to: toDate || undefined,
  }

  const facets = useQuery({
    queryKey: ['audit-logs-facets'],
    queryFn: api.auditLogFacets,
    staleTime: 60_000,
  })

  const logs = useQuery({
    queryKey: ['audit-logs', filterParams, limit, offset],
    queryFn: () => api.auditLogs({ ...filterParams, limit, offset }),
  })

  const items = logs.data?.items ?? []
  const total = logs.data?.total ?? 0
  const hasFilters = Boolean(searchInput || action || resourceType || status || actorEmail || fromDate || toDate)

  const resetFilters = () => {
    setSearchInput('')
    setAction('')
    setResourceType('')
    setStatus('')
    setActorEmail('')
    setFromDate('')
    setToDate('')
    setOffset(0)
  }

  const exportUrl = (format: 'csv' | 'json') => api.auditLogExportUrl({ ...filterParams, format })

  const diffEntries = selected?.diff && typeof selected.diff === 'object'
    ? Object.entries(selected.diff as Record<string, { old?: unknown; new?: unknown }>)
    : []

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="text-base">Audit Log Explorer</CardTitle>
            <p className="mt-0.5 text-xs text-slate-500">
              Append-only trail of state-changing actions, before/after diffs, and auth events ({total.toLocaleString()} matching).
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="outline" onClick={() => void logs.refetch()} disabled={logs.isFetching}>
              <RefreshCw className={`h-3.5 w-3.5 ${logs.isFetching ? 'animate-spin' : ''}`} />
              Refresh
            </Button>
            <a href={exportUrl('csv')} download className="inline-flex h-8 items-center gap-1.5 rounded-md border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800">
              <Download className="h-3.5 w-3.5" /> CSV
            </a>
            <a href={exportUrl('json')} download className="inline-flex h-8 items-center gap-1.5 rounded-md border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800">
              <Download className="h-3.5 w-3.5" /> JSON
            </a>
          </div>
        </CardHeader>

        <CardContent className="space-y-4">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-6">
            <div className="relative lg:col-span-2">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-slate-400" />
              <Input
                value={searchInput}
                onChange={(e) => { setSearchInput(e.target.value); setOffset(0) }}
                placeholder="Search action, resource ID, actor, metadata…"
                className="h-8 pl-8 text-xs"
              />
            </div>

            <select
              value={action}
              onChange={(e) => { setAction(e.target.value); setOffset(0) }}
              className="h-8 rounded-md border border-slate-200 bg-white px-2 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              aria-label="Filter by action"
            >
              <option value="">All actions</option>
              {(facets.data?.actions ?? []).map((a) => (
                <option key={a} value={a}>{a}</option>
              ))}
            </select>

            <select
              value={resourceType}
              onChange={(e) => { setResourceType(e.target.value); setOffset(0) }}
              className="h-8 rounded-md border border-slate-200 bg-white px-2 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              aria-label="Filter by resource type"
            >
              <option value="">All resources</option>
              {(facets.data?.resource_types ?? []).map((rt) => (
                <option key={rt} value={rt}>{rt}</option>
              ))}
            </select>

            <select
              value={status}
              onChange={(e) => { setStatus(e.target.value); setOffset(0) }}
              className="h-8 rounded-md border border-slate-200 bg-white px-2 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              aria-label="Filter by status"
            >
              <option value="">All statuses</option>
              <option value="success">success</option>
              <option value="denied">denied</option>
              <option value="failed">failed</option>
            </select>

            <Input
              value={actorEmail}
              onChange={(e) => { setActorEmail(e.target.value); setOffset(0) }}
              placeholder="Actor email…"
              className="h-8 text-xs"
            />
          </div>

          <div className="flex flex-wrap items-center gap-2 text-xs">
            <Filter className="h-3.5 w-3.5 text-slate-400" />
            <label className="flex items-center gap-1.5 text-slate-500">
              <span>From</span>
              <input
                type="date"
                value={fromDate}
                onChange={(e) => { setFromDate(e.target.value); setOffset(0) }}
                className="h-7 rounded-md border border-slate-200 bg-white px-2 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              />
            </label>
            <label className="flex items-center gap-1.5 text-slate-500">
              <span>To</span>
              <input
                type="date"
                value={toDate}
                onChange={(e) => { setToDate(e.target.value); setOffset(0) }}
                className="h-7 rounded-md border border-slate-200 bg-white px-2 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              />
            </label>
            {hasFilters && (
              <Button size="sm" variant="ghost" onClick={resetFilters} className="h-7 px-2 text-xs">
                <X className="h-3 w-3" /> Clear filters
              </Button>
            )}
          </div>

          <div className="overflow-x-auto rounded-lg border border-slate-200 dark:border-slate-800">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50 text-[11px] uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-3 py-2">Timestamp</th>
                  <th className="px-3 py-2">Actor</th>
                  <th className="px-3 py-2">Action</th>
                  <th className="px-3 py-2">Resource</th>
                  <th className="px-3 py-2">Status</th>
                  <th className="px-3 py-2 text-right">Details</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {logs.isLoading && (
                  <tr>
                    <td colSpan={6} className="px-3 py-6 text-center text-slate-500">Loading audit logs…</td>
                  </tr>
                )}
                {!logs.isLoading && items.length === 0 && (
                  <tr>
                    <td colSpan={6} className="px-3 py-6 text-center text-slate-500">No audit log entries match the current filters.</td>
                  </tr>
                )}
                {items.map((l) => {
                  const cat = auditCategory(l.action)
                  const link = resourceLink(l)
                  const hasDiff = Boolean(l.diff && Object.keys(l.diff).length > 0)
                  return (
                    <tr key={l.id} className="hover:bg-slate-50/70 dark:hover:bg-slate-900/40">
                      <td className="whitespace-nowrap px-3 py-2 text-slate-500">{formatDateTime(l.created_at)}</td>
                      <td className="px-3 py-2">
                        <div className="font-medium text-slate-800 dark:text-slate-200">
                          {l.actor_display_name || l.actor_email || 'System'}
                        </div>
                        {l.actor_email && (
                          <div className="text-[11px] text-slate-500">{l.actor_email}</div>
                        )}
                      </td>
                      <td className="px-3 py-2">
                        <div className="flex items-center gap-1.5">
                          <Badge variant="palette" className={`${AUDIT_CATEGORY_BADGE[cat]} shrink-0`}>{cat}</Badge>
                          <span className="font-mono text-[11px] text-slate-700 dark:text-slate-200">{l.action}</span>
                        </div>
                      </td>
                      <td className="px-3 py-2">
                        <div className="text-slate-700 dark:text-slate-200">{l.resource_type}</div>
                        {l.resource_id && (
                          link ? (
                            <Link to={link} className="font-mono text-[11px] text-emerald-600 hover:underline dark:text-emerald-400">
                              {l.resource_id}
                            </Link>
                          ) : (
                            <div className="max-w-[220px] truncate font-mono text-[11px] text-slate-500" title={l.resource_id}>
                              {l.resource_id}
                            </div>
                          )
                        )}
                      </td>
                      <td className="px-3 py-2">
                        <Badge variant="palette" className={STATUS_BADGE[l.status] ?? STATUS_BADGE.success}>
                          {l.status || 'success'}
                        </Badge>
                      </td>
                      <td className="px-3 py-2 text-right">
                        <Button
                          size="sm"
                          variant="ghost"
                          className="h-7 px-2 text-xs"
                          onClick={() => {
                            setSelected(l)
                            setDetailTab(hasDiff ? 'diff' : 'raw')
                          }}
                        >
                          <Eye className="h-3.5 w-3.5" />
                          {hasDiff ? 'Diff' : 'Inspect'}
                        </Button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>

          {total > limit && (
            <div className="flex items-center justify-between text-xs text-slate-500">
              <span>
                Showing {offset + 1}–{Math.min(offset + items.length, total)} of {total.toLocaleString()}
              </span>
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
      </Card>

      <Modal
        title={selected ? `Audit Entry — ${selected.action}` : 'Audit Entry'}
        open={Boolean(selected)}
        onClose={() => setSelected(null)}
        maxWidthClass="max-w-3xl"
      >
        {selected && (
          <div className="space-y-4 text-xs">
            <div className="grid grid-cols-2 gap-2 rounded-lg border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-900/50 sm:grid-cols-3">
              <div>
                <div className="text-[10px] uppercase text-slate-400">Timestamp</div>
                <div className="font-medium">{formatDateTime(selected.created_at)}</div>
              </div>
              <div>
                <div className="text-[10px] uppercase text-slate-400">Actor</div>
                <div className="font-medium">{selected.actor_display_name || selected.actor_email || 'System'}</div>
                {selected.actor_email && <div className="text-[11px] text-slate-500">{selected.actor_email}</div>}
              </div>
              <div>
                <div className="text-[10px] uppercase text-slate-400">Status</div>
                <Badge variant="palette" className={STATUS_BADGE[selected.status] ?? STATUS_BADGE.success}>{selected.status}</Badge>
              </div>
              <div>
                <div className="text-[10px] uppercase text-slate-400">Resource</div>
                <div className="font-mono break-all">{selected.resource_type}{selected.resource_id ? ` / ${selected.resource_id}` : ''}</div>
              </div>
              <div>
                <div className="text-[10px] uppercase text-slate-400">IP Address</div>
                <div className="font-mono">{selected.ip_address || '—'}</div>
              </div>
              <div>
                <div className="text-[10px] uppercase text-slate-400">Request ID</div>
                <div className="truncate font-mono" title={selected.request_id ?? ''}>{selected.request_id || '—'}</div>
              </div>
            </div>

            <div className="flex gap-1 border-b border-slate-200 dark:border-slate-800">
              {(
                [
                  ['diff', `Field Diff (${diffEntries.length})`],
                  ['before_after', 'Before / After'],
                  ['raw', 'Metadata & Context'],
                ] as const
              ).map(([k, label]) => (
                <button
                  key={k}
                  type="button"
                  onClick={() => setDetailTab(k)}
                  className={`border-b-2 px-3 py-1.5 text-xs font-medium ${
                    detailTab === k
                      ? 'border-emerald-600 text-emerald-700 dark:text-emerald-400'
                      : 'border-transparent text-slate-500 hover:text-slate-700'
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>

            {detailTab === 'diff' && (
              diffEntries.length === 0 ? (
                <p className="py-4 text-slate-500">No field-level diff captured for this event.</p>
              ) : (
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
                      {diffEntries.map(([field, change]) => (
                        <tr key={field}>
                          <td className="px-3 py-1.5 font-mono font-medium text-slate-700 dark:text-slate-200">{field}</td>
                          <td className="max-w-[260px] break-all bg-rose-50/50 px-3 py-1.5 font-mono text-rose-700 dark:bg-rose-950/20 dark:text-rose-300">
                            {formatDiffValue(change?.old)}
                          </td>
                          <td className="max-w-[260px] break-all bg-emerald-50/50 px-3 py-1.5 font-mono text-emerald-700 dark:bg-emerald-950/20 dark:text-emerald-300">
                            {formatDiffValue(change?.new)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )
            )}

            {detailTab === 'before_after' && (
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <div className="mb-1 text-[11px] font-semibold uppercase text-slate-500">Before State</div>
                  <pre className="max-h-72 overflow-auto rounded-md border border-slate-200 bg-slate-50 p-2.5 font-mono text-[11px] dark:border-slate-800 dark:bg-slate-950">
                    {selected.before_state ? JSON.stringify(selected.before_state, null, 2) : '—'}
                  </pre>
                </div>
                <div>
                  <div className="mb-1 text-[11px] font-semibold uppercase text-slate-500">After State</div>
                  <pre className="max-h-72 overflow-auto rounded-md border border-slate-200 bg-slate-50 p-2.5 font-mono text-[11px] dark:border-slate-800 dark:bg-slate-950">
                    {selected.after_state ? JSON.stringify(selected.after_state, null, 2) : '—'}
                  </pre>
                </div>
              </div>
            )}

            {detailTab === 'raw' && (
              <div className="space-y-2">
                {selected.user_agent && (
                  <div className="text-[11px] text-slate-500">
                    <span className="font-semibold">User-Agent:</span> {selected.user_agent}
                  </div>
                )}
                <pre className="max-h-72 overflow-auto rounded-md border border-slate-200 bg-slate-50 p-2.5 font-mono text-[11px] dark:border-slate-800 dark:bg-slate-950">
                  {JSON.stringify(selected.metadata ?? {}, null, 2)}
                </pre>
              </div>
            )}
          </div>
        )}
      </Modal>
    </div>
  )
}
