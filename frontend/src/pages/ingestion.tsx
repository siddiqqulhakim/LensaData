import { useCallback, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Copy,
  Info,
  Pencil,
  Play,
  Plug,
  RotateCcw,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  UploadCloud,
  XCircle,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { IngestionRun, Service } from '@/api/client'
import { StructuredLogViewer } from '@/components/ingestion/structured-log-viewer'
import { ServiceEditorDrawer } from '@/components/ingestion/service-editor-drawer'
import { DbtUploadDrawer } from '@/components/ingestion/dbt-upload-drawer'
import { Badge, Button, Card, CardContent, CardTitle } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import Modal from '@/components/modal'
import { statusBadgeClass } from '@/lib/badges'
import { useToast } from '@/components/toast'
import { PlatformIcon } from '@/components/platform-icon'
import { ForbiddenPage } from '@/pages/errors'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'
import { formatDateTime, relativeTime } from '@/lib/utils'

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

function statusBadge(status: string) {
  return <Badge variant="palette" className={statusBadgeClass(status)}>{status}</Badge>
}

function platformIcon(platform: string) {
  return <PlatformIcon platform={platform} className="h-4 w-4" />
}

// ---------------------------------------------------------------------------
// Runs tab
// ---------------------------------------------------------------------------

function formatDuration(startedAt?: string | null, finishedAt?: string | null): string {
  if (!startedAt || !finishedAt) return '—'
  const ms = new Date(finishedAt).getTime() - new Date(startedAt).getTime()
  if (!Number.isFinite(ms) || ms < 0) return '—'
  if (ms < 1000) return `${ms} ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`
  const m = Math.floor(ms / 60_000)
  const s = Math.round((ms % 60_000) / 1000)
  return `${m}m ${s}s`
}

type ProgressInfo = {
  phase?: string
  phases_done?: string[]
  tables_total?: number
  columns_total?: number
  tags_total?: number
  dependencies_total?: number
  assets_total?: number
  edges_total?: number
  column_edges_total?: number
  events_total?: number
  events_sent?: number
  lineaged_queries_total?: number
  get_lineage_done?: number
  get_lineage_total?: number
  get_lineage_table_edges?: number
  get_lineage_column_edges?: number
  query_history?: {
    fetched?: number
    limit?: number
    window_index?: number
    windows_total?: number
    parsed?: number
    distinct_shapes?: number
    incremental?: boolean
  }
  access_history?: {
    fetched?: number
    limit?: number
    window_index?: number
    windows_total?: number
  }
  message?: string
  send_failures?: number
}

function progressSummary(p: ProgressInfo): { label: string; percent?: number } {
  const phase = p.phase ?? ''
  if (phase === 'completed') return { label: 'Completed', percent: 100 }
  if (phase === 'send_failed') return { label: 'Send failed — resumable' }
  const qh = p.query_history
  if (phase === 'get_lineage' && p.get_lineage_total) {
    const pct = Math.min(100, Math.round(((p.get_lineage_done ?? 0) / p.get_lineage_total) * 100))
    return {
      label: `GET_LINEAGE ${p.get_lineage_done ?? 0}/${p.get_lineage_total} · ${p.get_lineage_table_edges ?? 0} table / ${p.get_lineage_column_edges ?? 0} col edges`,
      percent: pct,
    }
  }
  if (phase === 'query_history' && qh && qh.limit) {
    const pct = Math.min(100, Math.round(((qh.fetched ?? 0) / qh.limit) * 100))
    const inc = qh.incremental ? ' (incremental)' : ''
    const shapes = typeof qh.distinct_shapes === 'number' ? ` · ${qh.distinct_shapes} shapes` : ''
    return { label: `Query history${inc} ${qh.fetched ?? 0}/${qh.limit}${shapes} · parsed ${qh.parsed ?? 0}`, percent: pct }
  }
  const ah = p.access_history
  if (phase === 'access_history' && ah && ah.limit) {
    const pct = Math.min(100, Math.round(((ah.fetched ?? 0) / ah.limit) * 100))
    return { label: `Access history ${ah.fetched ?? 0}/${ah.limit}`, percent: pct }
  }
  if (phase === 'sending' && p.events_total) {
    const pct = Math.min(100, Math.round(((p.events_sent ?? 0) / p.events_total) * 100))
    return { label: `Sending events ${p.events_sent ?? 0}/${p.events_total}`, percent: pct }
  }
  if (phase === 'extract') return { label: `Extracting metadata (${p.tables_total ?? 0} tables · ${p.columns_total ?? 0} columns)` }
  if (phase === 'tags') return { label: `Attaching object tags (${p.tables_total ?? 0} tables)` }
  if (phase === 'constraints_ddl') return { label: `Fetching constraints & DDL (${p.tables_total ?? 0} tables)` }
  if (phase === 'columns') return { label: `Loading columns (${p.tables_total ?? 0} tables)` }
  if (phase === 'tables') return { label: 'Listing tables' }
  if (phase === 'object_dependencies') return { label: 'Reading object dependencies' }
  if (phase === 'query_history') return { label: 'Query history' }
  if (phase === 'access_history') return { label: 'Access history' }
  if (phase === 'get_lineage') return { label: 'GET_LINEAGE' }
  return { label: p.message || phase || 'Starting…' }
}

function RunProgressBar({ run }: { run: IngestionRun }) {
  const active = run.status === 'queued' || run.status === 'running'
  const progress = useQuery({
    queryKey: ['ingestion-run-progress', run.run_id],
    queryFn: () => api.ingestionRunProgress(run.run_id),
    enabled: active,
    retry: false,
    refetchInterval: active ? 3000 : false,
  })
  const p = ((progress.data?.progress ?? run.progress ?? {}) as ProgressInfo) ?? {}
  const { label, percent } = progressSummary(p)
  if (!active && !p.phase) return null
  return (
    <div className="rounded-md border border-slate-200 bg-white px-2.5 py-2 dark:border-slate-800 dark:bg-slate-900/60">
      <div className="flex items-center justify-between gap-2 text-xs">
        <span className="font-medium text-slate-700 dark:text-slate-200">{label}</span>
        {typeof percent === 'number' && <span className="tabular-nums text-slate-500">{percent}%</span>}
      </div>
      <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
        <div
          className={`h-full rounded-full transition-all ${percent === undefined ? 'w-1/3 animate-pulse bg-sky-500' : 'bg-sky-500'}`}
          style={percent === undefined ? undefined : { width: `${percent}%` }}
        />
      </div>
    </div>
  )
}

function RunWarningsPanel({ warnings }: { warnings: string[] }) {
  const [expanded, setExpanded] = useState(false)
  const [query, setQuery] = useState('')
  const toast = useToast()

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return warnings
    return warnings.filter((w) => w.toLowerCase().includes(q))
  }, [warnings, query])

  if (warnings.length === 0) return null

  const copyAll = () => {
    void navigator.clipboard?.writeText(warnings.join('\n'))
    toast.success(`Copied ${warnings.length} warning${warnings.length === 1 ? '' : 's'}`)
  }

  return (
    <div className="rounded-md border border-amber-200 bg-amber-50 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
      <div className="flex items-center gap-2 px-2.5 py-1.5">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left hover:text-amber-950 dark:hover:text-amber-100"
        >
          {expanded ? <ChevronDown className="h-3.5 w-3.5 shrink-0" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0" />}
          <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
          <span className="shrink-0 font-semibold">Warnings ({warnings.length})</span>
          {!expanded && (
            <span className="truncate font-normal text-amber-700/80 dark:text-amber-300/75">
              — {warnings[0]}
            </span>
          )}
        </button>
        <div className="flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            onClick={copyAll}
            title="Copy all warnings"
            aria-label="Copy all warnings"
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-amber-700 hover:bg-amber-100 dark:text-amber-300 dark:hover:bg-amber-900/50"
          >
            <Copy className="h-3 w-3" /> Copy
          </button>
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="rounded px-1.5 py-0.5 text-[11px] font-medium text-amber-800 hover:bg-amber-100 dark:text-amber-200 dark:hover:bg-amber-900/50"
          >
            {expanded ? 'Hide' : 'Show'}
          </button>
        </div>
      </div>

      {expanded && (
        <div className="border-t border-amber-200/80 px-2.5 py-2 dark:border-amber-800/70">
          {warnings.length > 5 && (
            <div className="mb-2 flex items-center gap-2">
              <div className="relative flex-1">
                <Search className="pointer-events-none absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-amber-600/70 dark:text-amber-400/70" />
                <input
                  type="text"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder="Filter warnings…"
                  aria-label="Filter warnings"
                  className="h-7 w-full rounded border border-amber-300/80 bg-white/80 pl-6 pr-2 text-xs text-slate-800 placeholder:text-slate-400 focus:border-amber-500 focus:outline-none dark:border-amber-800 dark:bg-slate-900/70 dark:text-slate-100"
                />
              </div>
              {query.trim() && (
                <span className="shrink-0 text-[11px] tabular-nums text-amber-700 dark:text-amber-300">
                  {filtered.length}/{warnings.length}
                </span>
              )}
            </div>
          )}
          <div className="max-h-56 overflow-y-auto pr-1">
            {filtered.length === 0 ? (
              <div className="py-2 text-center text-[11px] text-amber-700/80 dark:text-amber-300/70">
                No warnings match “{query}”.
              </div>
            ) : (
              <ul className="list-disc space-y-1 pl-4">
                {filtered.map((w, i) => (
                  <li key={i} className="break-words leading-snug">{w}</li>
                ))}
              </ul>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

function RunSummaryStrip({ run }: { run: IngestionRun }) {
  const parts: string[] = [
    `${run.assets_upserted} assets upserted`,
    `${run.assets_enriched ?? 0} enriched`,
    `${run.assets_stale ?? 0} stale`,
    `${run.edges_upserted} table edges`,
    `${run.column_edges_upserted ?? 0} column edges`,
  ]
  const warnings = (run.warnings ?? []) as string[]
  if (warnings.length > 0) parts.push(`${warnings.length} warning${warnings.length === 1 ? '' : 's'}`)
  return (
    <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs text-slate-600 dark:text-slate-300">
      {parts.map((p, i) => (
        <span key={p} className="inline-flex items-center gap-1.5">
          {i > 0 && <span className="text-slate-300 dark:text-slate-600">·</span>}
          <span className={p.includes('warning') ? 'font-medium text-amber-700 dark:text-amber-400' : ''}>{p}</span>
        </span>
      ))}
    </div>
  )
}

function RunRow({ run, onRetried }: { run: IngestionRun; onRetried?: () => void }) {
  const [open, setOpen] = useState(false)
  const toast = useToast()
  const warnings = (run.warnings ?? []) as string[]
  const resumable = run.source_type === 'snowflake' && (run.status === 'failed' || run.status === 'partial')
  const retry = useMutation({
    mutationFn: () => api.ingestionRunRetry(run.run_id),
    onSuccess: () => {
      toast.success(`Resuming run — ${run.run_id.slice(0, 16)}…`)
      onRetried?.()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })
  const icon =
    run.status === 'completed' ? <CheckCircle2 className="h-4 w-4 text-emerald-600" /> :
    run.status === 'failed' ? <XCircle className="h-4 w-4 text-red-500" /> :
    run.status === 'partial' ? <Info className="h-4 w-4 text-amber-500" /> :
    <Clock className="h-4 w-4 text-slate-400" />
  const active = run.status === 'queued' || run.status === 'running'
  const logs = useQuery({
    queryKey: ['ingestion-run-logs', run.run_id],
    queryFn: () => api.ingestionRunLogs(run.run_id, { limit: 1000, tail: true }),
    enabled: open,
    retry: false,
    refetchInterval: open && active ? 2000 : false,
  })
  const logTotal = logs.data?.total ?? 0
  const logShown = logs.data?.logs?.length ?? 0
  const logNote = logTotal > logShown && logShown > 0
    ? `showing latest ${logShown} of ${logTotal} logs`
    : logTotal > 0 && logShown > 0
      ? `${logShown} logs`
      : undefined
  const copyRunId = () => {
    void navigator.clipboard?.writeText(run.run_id)
  }
  return (
    <>
      <tr className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
        <td className="w-8 px-3 py-2.5">
          <button
            type="button"
            onClick={() => setOpen((v) => !v)}
            aria-label="Toggle run details and logs"
            aria-expanded={open}
            className="rounded p-0.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800"
          >
            {open ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
          </button>
        </td>
        <td className="px-3 py-2.5">
          <div className="flex items-center gap-1.5">
            {icon}
            <div className="min-w-0">
              <div className="truncate text-xs font-medium">{run.service_name ?? run.source_type}</div>
              <div className="group flex items-center gap-1">
                <span className="truncate font-mono text-[10px] text-slate-400" title={run.run_id}>
                  {run.run_id.length > 26 ? `${run.run_id.slice(0, 26)}…` : run.run_id}
                </span>
                <button
                  type="button"
                  onClick={copyRunId}
                  aria-label="Copy run id"
                  className="shrink-0 text-slate-300 opacity-0 transition-opacity hover:text-slate-500 group-hover:opacity-100 dark:text-slate-600 dark:hover:text-slate-300"
                >
                  <Copy className="h-3 w-3" />
                </button>
              </div>
            </div>
          </div>
        </td>
        <td className="px-3 py-2.5"><Badge variant="secondary">{run.source_type}</Badge></td>
        <td className="px-3 py-2.5">{statusBadge(run.status)}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">{run.assets_upserted}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">{run.assets_enriched ?? 0}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">{run.assets_stale ?? 0}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">
          <span className="block text-sm font-medium leading-tight">{run.edges_upserted} table</span>
          <span className="block text-[11px] text-slate-500 leading-tight">{run.column_edges_upserted ?? 0} col</span>
        </td>
        <td className="px-3 py-2.5 text-right text-xs tabular-nums text-slate-500">{formatDuration(run.started_at, run.finished_at)}</td>
        <td className="px-3 py-2.5 text-xs text-slate-500" title={run.started_at ? formatDateTime(run.started_at) : ''}>
          {run.started_at ? relativeTime(run.started_at) : '—'}
        </td>
        <td className="px-3 py-2.5 text-xs text-slate-500">{run.uploaded_by_name ?? '—'}</td>
      </tr>
      {open && (
        <tr className="border-b border-slate-100 bg-slate-50/60 dark:border-slate-800/70 dark:bg-slate-900/40">
          <td />
          <td colSpan={10} className="space-y-3 px-3 py-3">
            <RunSummaryStrip run={run} />
            <RunProgressBar run={run} />
            {run.error_message && (
              <div className="rounded-md border border-rose-200 bg-rose-50 px-2.5 py-1.5 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/30 dark:text-rose-300">
                <span className="font-semibold">Error:</span> {run.error_message}
              </div>
            )}
            <RunWarningsPanel warnings={warnings} />
            {resumable && (
              <div className="flex flex-wrap items-center gap-2 rounded-md border border-amber-200 bg-amber-50 px-2.5 py-1.5 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
                <span className="flex-1">This run stopped before finishing. Resume from its checkpoint to skip completed phases.</span>
                <Button size="sm" variant="outline" disabled={retry.isPending} onClick={() => retry.mutate()}>
                  <RotateCcw className="h-3.5 w-3.5" /> {retry.isPending ? 'Resuming…' : 'Resume Run'}
                </Button>
              </div>
            )}
            <div>
              <div className="mb-1.5 flex items-center gap-2 text-[11px] font-semibold uppercase tracking-wider text-slate-500">
                Run log
                {active ? <span className="text-[10px] font-normal normal-case text-slate-400">(auto-refreshing)</span> : null}
                {logs.isFetching ? <RefreshCw className="h-3 w-3 animate-spin text-slate-400" /> : null}
              </div>
              {logs.isError ? (
                <div className="rounded-md border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/30 dark:text-rose-300">
                  Failed to load logs: {logs.error instanceof ApiError ? logs.error.message : String(logs.error)}
                </div>
              ) : (
                <StructuredLogViewer
                  entries={logs.data?.logs ?? []}
                  live={active}
                  filename={`${run.run_id}.log`}
                  note={logNote}
                  allEntries={async () => (await api.ingestionRunLogsAll(run.run_id)).logs}
                  emptyLabel={logs.isLoading ? 'Loading logs…' : active ? 'Waiting for worker log entries…' : 'No log entries recorded for this run.'}
                  maxHeightClass="max-h-[420px]"
                />
              )}
            </div>
          </td>
        </tr>
      )}
    </>
  )
}

function RunsTab({ canRun, services }: { canRun: boolean; services: Service[] }) {
  const queryClient = useQueryClient()
  const [serviceFilter, setServiceFilter] = useState('')
  const [statusFilter, setStatusFilter] = useState('')
  const runs = useQuery({
    queryKey: ['ingestion-runs', serviceFilter, statusFilter],
    queryFn: () => api.ingestionRuns({ limit: 50, service_id: serviceFilter || undefined, status: statusFilter || undefined }),
    enabled: canRun,
    retry: false,
    refetchInterval: (query) => {
      const data = query.state.data
      const active = data?.runs?.some((r) => r.status === 'queued' || r.status === 'running')
      return active ? 3000 : false
    },
  })
  const refresh = useCallback(() => { void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] }) }, [queryClient])
  const allRuns = (runs.data?.runs ?? []).filter((r) => r.source_type !== 'query_history')
  const total = runs.data?.total ?? allRuns.length
  const serviceOptions = useMemo(
    () => [
      { value: '', label: 'All services' },
      ...services.map((s) => ({ value: s.id, label: s.display_name, description: s.name })),
    ],
    [services],
  )

  return (
    <Card>
      <div className="flex flex-row flex-wrap items-center justify-between gap-3 px-6 pb-3 pt-6">
        <div className="flex items-baseline gap-2">
          <CardTitle className="text-base">Run History</CardTitle>
          <span className="text-xs text-slate-500">{total} run{total === 1 ? '' : 's'}</span>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="w-44">
            <SelectMenu
              value={serviceFilter}
              onValueChange={setServiceFilter}
              options={serviceOptions}
              placeholder="All services"
              ariaLabel="Filter by service"
              className="h-9"
            />
          </div>
          <div className="w-40">
            <SelectMenu
              value={statusFilter}
              onValueChange={setStatusFilter}
              ariaLabel="Filter by status"
              className="h-9"
              options={[
              { value: '', label: 'All statuses' },
              { value: 'queued', label: 'queued' },
              { value: 'running', label: 'running' },
              { value: 'completed', label: 'completed' },
              { value: 'partial', label: 'partial' },
              { value: 'failed', label: 'failed' },
              ]}
            />
          </div>
          <Button size="sm" variant="outline" onClick={refresh} className="h-9">
            <RefreshCw className="h-3.5 w-3.5" /> Refresh
          </Button>
        </div>
      </div>
      <CardContent className="p-0">
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead className="border-b border-slate-200 bg-slate-50 text-left text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
              <tr>
                <th className="w-8 px-3 py-2.5" />
                <th className="px-3 py-2.5 font-medium">Service / Run</th>
                <th className="px-3 py-2.5 font-medium">Source</th>
                <th className="px-3 py-2.5 font-medium">Status</th>
                <th className="px-3 py-2.5 text-right font-medium">Upserted</th>
                <th className="px-3 py-2.5 text-right font-medium">Enriched</th>
                <th className="px-3 py-2.5 text-right font-medium">Stale</th>
                <th className="px-3 py-2.5 text-right font-medium">Edges</th>
                <th className="px-3 py-2.5 text-right font-medium">Duration</th>
                <th className="px-3 py-2.5 font-medium">Started</th>
                <th className="px-3 py-2.5 font-medium">Triggered By</th>
              </tr>
            </thead>
            <tbody>
              {runs.isLoading && <tr><td colSpan={11} className="px-4 py-8 text-center text-slate-500">Loading runs…</td></tr>}
              {!runs.isLoading && allRuns.length === 0 && (
                <tr>
                  <td colSpan={11} className="px-4 py-12 text-center">
                    <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No ingestion runs yet</div>
                    <div className="mt-1 text-xs text-slate-500">Run a Snowflake service or upload dbt artifacts to get started.</div>
                  </td>
                </tr>
              )}
              {allRuns.map((r) => <RunRow key={r.id} run={r} onRetried={refresh} />)}
            </tbody>
          </table>
        </div>
      </CardContent>
    </Card>
  )
}

// ---------------------------------------------------------------------------
// Services tab
// ---------------------------------------------------------------------------

function ServicesTab({
  services,
  isLoading,
  canRun,
  onEdit,
  onChanged,
  onUpload,
  onShowRuns,
}: {
  services: Service[]
  isLoading: boolean
  canRun: boolean
  onEdit: (s: Service) => void
  onChanged: () => void
  onUpload: (s: Service) => void
  onShowRuns: () => void
}) {
  const toast = useToast()
  const queryClient = useQueryClient()
  const [testingId, setTestingId] = useState<string | null>(null)
  const [runningId, setRunningId] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Service | null>(null)

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
    onChanged()
  }

  const testMutation = useMutation({
    mutationFn: (id: string) => api.serviceTest(id),
    onMutate: (id) => setTestingId(id),
    onSuccess: (res) => {
      if (res.ok) toast.success(res.message)
      else toast.error(res.message)
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => { setTestingId(null); invalidate() },
  })

  const runMutation = useMutation({
    mutationFn: (id: string) => api.serviceRun(id),
    onMutate: (id) => setRunningId(id),
    onSuccess: (res) => {
      toast.success(`Snowflake run queued — ${res.run_id.slice(0, 12)}…`)
      invalidate()
      // Jump to the Runs tab so the user sees the stateful progress bar.
      onShowRuns()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => setRunningId(null),
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.serviceDelete(id),
    onSuccess: () => { toast.success('Service deleted'); setDeleteTarget(null); invalidate() },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  return (
    <>
      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Service</th>
                  <th className="px-4 py-2.5 font-medium">Platform</th>
                  <th className="px-4 py-2.5 font-medium">Target</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 text-right font-medium">Assets</th>
                  <th className="px-4 py-2.5 font-medium">Last Test</th>
                  <th className="px-4 py-2.5 font-medium">Last Run</th>
                  <th className="px-4 py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody>
                {isLoading && <tr><td colSpan={8} className="px-4 py-8 text-center text-slate-500">Loading services…</td></tr>}
                {!isLoading && services.length === 0 && (
                  <tr>
                    <td colSpan={8} className="px-4 py-12 text-center">
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No services yet</div>
                      <div className="mt-1 text-xs text-slate-500">Click “+ Add Service” to register a Snowflake or dbt connector.</div>
                    </td>
                  </tr>
                )}
                {services.map((s) => (
                  <tr key={s.id} className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
                    <td className="px-4 py-3">
                      <div className="min-w-0">
                        <div className="truncate font-medium">{s.display_name}</div>
                        <div className="truncate font-mono text-[11px] text-slate-500">{s.name}</div>
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <span className="inline-flex items-center gap-1.5 text-xs font-medium capitalize">
                        {platformIcon(s.platform)} {s.platform}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-xs text-slate-500">
                      {s.target_service_name ? (
                        <span className="inline-flex items-center gap-1 font-mono">
                          → <PlatformIcon platform={services.find((x) => x.id === s.target_service_id)?.platform ?? 'snowflake'} className="h-3.5 w-3.5" />
                          {s.target_service_name}
                        </span>
                      ) : '—'}
                    </td>
                    <td className="px-4 py-3">
                      <Badge variant="palette" className={s.is_enabled ? statusBadgeClass('enabled') : statusBadgeClass('disabled')}>
                        {s.is_enabled ? 'enabled' : 'disabled'}
                      </Badge>
                    </td>
                    <td className="px-4 py-3 text-right tabular-nums">{s.asset_count}</td>
                    <td className="px-4 py-3">
                      {s.last_test_status ? (
                        <div title={s.last_test_message ?? ''} className="flex w-fit flex-col items-start gap-0.5">
                          <Badge variant="palette" className={s.last_test_status === 'ok' ? statusBadgeClass('success') : statusBadgeClass('fail')}>
                            {s.last_test_status}
                          </Badge>
                          <span className="text-[10px] text-slate-400" title={s.last_tested_at ? formatDateTime(s.last_tested_at) : ''}>
                            {s.last_tested_at ? relativeTime(s.last_tested_at) : ''}
                          </span>
                        </div>
                      ) : <span className="text-xs text-slate-400">—</span>}
                    </td>
                    <td className="px-4 py-3">
                      {s.last_run_status ? (
                        <div className="flex w-fit flex-col items-start gap-0.5">
                          {statusBadge(s.last_run_status)}
                          <span className="text-[10px] text-slate-400" title={s.last_run_at ? formatDateTime(s.last_run_at) : ''}>
                            {s.last_run_at ? relativeTime(s.last_run_at) : ''}
                          </span>
                        </div>
                      ) : <span className="text-xs text-slate-400">—</span>}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap items-center justify-end gap-1">
                        {s.platform === 'snowflake' && canRun && (
                          <>
                            <Button size="sm" variant="outline" disabled={testingId === s.id} onClick={() => testMutation.mutate(s.id)}>
                              <Plug className="h-3.5 w-3.5" /> {testingId === s.id ? 'Testing…' : 'Test Connection'}
                            </Button>
                            <Button size="sm" disabled={runningId === s.id || !s.is_enabled} onClick={() => runMutation.mutate(s.id)}>
                              <Play className="h-3.5 w-3.5" /> {runningId === s.id ? 'Running…' : 'Run Now'}
                            </Button>
                          </>
                        )}
                        {s.platform === 'dbt' && (
                          <Button size="sm" variant="outline" onClick={() => onUpload(s)}>
                            <UploadCloud className="h-3.5 w-3.5" /> Upload Artifacts
                          </Button>
                        )}
                        {canRun && (
                          <>
                            <Button size="sm" variant="ghost" onClick={() => onEdit(s)} aria-label={`Edit ${s.name}`}>
                              <Pencil className="h-3.5 w-3.5" />
                            </Button>
                            <Button size="sm" variant="ghost" className="text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:hover:bg-rose-950/30" onClick={() => setDeleteTarget(s)} aria-label={`Delete ${s.name}`}>
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
      <Modal title={`Delete Service — ${deleteTarget?.display_name ?? ''}`} open={Boolean(deleteTarget)} onClose={() => setDeleteTarget(null)}>
        <div className="space-y-3 text-sm">
          <p>
            Are you sure you want to delete <span className="font-medium">{deleteTarget?.display_name}</span>?
          </p>
          <p className="text-xs text-slate-500">
            Catalog assets ingested by this service remain in the catalog but lose their service link (`service_id = NULL`).
            Services referenced as a target by a dbt service cannot be deleted.
          </p>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={deleteMutation.isPending || !deleteTarget}
              onClick={() => deleteTarget && deleteMutation.mutate(deleteTarget.id)}
            >
              {deleteMutation.isPending ? 'Deleting…' : 'Delete Service'}
            </Button>
          </div>
        </div>
      </Modal>
    </>
  )
}

// ---------------------------------------------------------------------------
// Page
// ---------------------------------------------------------------------------

export default function IngestionPage() {
  const queryClient = useQueryClient()
  const canRun = usePermission('ingestion:run')
  const canAdmin = usePermission('admin:manage')
  const canAnywhere = useHasPermissionAnywhere('ingestion:run')
  const canManage = canRun || canAdmin || canAnywhere
  const [tab, setTab] = useState<'services' | 'runs'>('services')
  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<Service | null>(null)
  const [uploadTarget, setUploadTarget] = useState<Service | null>(null)

  const services = useQuery({
    queryKey: ['services'],
    queryFn: () => api.services(),
    enabled: canManage,
    retry: false,
  })
  const serviceList = services.data?.services ?? []

  const refreshAll = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
  }, [queryClient])

  if (!canManage) return <ForbiddenPage />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <Plug className="h-6 w-6 text-emerald-600" /> Ingestion
          </h1>
          <p className="text-sm text-slate-500">Manage connectors (services) and monitor ingestion runs.</p>
        </div>
        {canRun && (
          <Button onClick={() => { setEditing(null); setFormOpen(true) }}>
            <Plus className="h-4 w-4" /> Add Service
          </Button>
        )}
      </div>

      <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-1 dark:border-slate-700 dark:bg-slate-900">
        {(['services', 'runs'] as const).map((t) => (
          <button
            key={t}
            type="button"
            onClick={() => setTab(t)}
            className={`rounded-md px-4 py-1.5 text-sm font-medium capitalize transition-colors ${
              tab === t ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100' : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
            }`}
          >
            {t === 'services' ? `Services (${serviceList.length})` : 'Runs'}
          </button>
        ))}
      </div>

      {tab === 'services' && (
        <>
          <ServicesTab
            services={serviceList}
            isLoading={services.isLoading}
            canRun={canRun || canAdmin}
            onEdit={(s) => { setEditing(s); setFormOpen(true) }}
            onChanged={refreshAll}
            onUpload={(s) => setUploadTarget(s)}
            onShowRuns={() => setTab('runs')}
          />
          {!services.isLoading && serviceList.length > 0 && !serviceList.some((s) => s.platform === 'dbt') && (
            <p className="px-1 text-xs text-slate-500">
              Tip: add a <span className="font-medium">dbt</span> service (Add Service → dbt) to upload manifest/catalog artifacts from the UI.
            </p>
          )}
        </>
      )}
      {tab === 'runs' && <RunsTab canRun={canRun || canAdmin} services={serviceList} />}

      <ServiceEditorDrawer
        open={formOpen}
        editing={editing}
        services={serviceList}
        onClose={() => { setFormOpen(false); setEditing(null) }}
        onSaved={refreshAll}
        onUpload={(s) => { setFormOpen(false); setEditing(null); setUploadTarget(s) }}
      />

      <DbtUploadDrawer
        open={Boolean(uploadTarget)}
        service={uploadTarget}
        onClose={() => setUploadTarget(null)}
        onUploaded={() => {
          refreshAll()
          setTab('runs')
        }}
      />
    </div>
  )
}