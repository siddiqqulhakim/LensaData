import { useEffect, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { CheckCircle2, ChevronDown, Copy, Search, TriangleAlert, X, XCircle } from 'lucide-react'
import { api } from '@/api/client'
import type { QualityAssertion } from '@/api/client'
import { Badge, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { qualityStatusBadgeClass } from '@/lib/badges'
import { useToast } from '@/components/toast'
import { cn, formatDateTime, relativeTime } from '@/lib/utils'

const DIMENSIONS = ['completeness', 'uniqueness', 'validity', 'accuracy', 'consistency', 'timeliness']
const STATUSES = ['pass', 'fail', 'warn', 'error', 'skipped', 'not_run']
const SEVERITIES = ['error', 'warn']
const PAGE_SIZES = [25, 50, 100]

function statusLabel(status?: string | null): string {
  if (!status) return 'Not Run (Manifest Only)'
  if (status === 'not_run') return 'Not Run (Manifest Only)'
  return status
}

function statusBadgeClass(status?: string | null): string {
  if (status === 'not_run' || status === 'skipped') {
    return 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'
  }
  return qualityStatusBadgeClass(status)
}

/** Format a duration in seconds as "172 ms" / "1.25 s". */
export function formatDurationSeconds(sec?: number | null): string {
  if (sec === null || sec === undefined || Number.isNaN(sec)) return '—'
  if (sec < 1) return `${Math.round(sec * 1000)} ms`
  return `${sec.toFixed(2)} s`
}

/** Human readable byte size, e.g. "9.59 GB". */
export function formatBytes(n?: number | null): string {
  if (n === null || n === undefined || Number.isNaN(n)) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 100 ? Math.round(v) : v.toFixed(v >= 10 ? 1 : 2)} ${units[i]}`
}

/** Compact number, e.g. 288637068 -> "288.6M". */
export function formatCompactNumber(n?: number | null): string {
  if (n === null || n === undefined || Number.isNaN(n)) return '—'
  const abs = Math.abs(n)
  if (abs >= 1e12) return `${(n / 1e12).toFixed(1)}T`
  if (abs >= 1e9) return `${(n / 1e9).toFixed(1)}B`
  if (abs >= 1e6) return `${(n / 1e6).toFixed(1)}M`
  if (abs >= 1e3) return `${(n / 1e3).toFixed(1)}K`
  return String(n)
}

function SeverityPill({ severity }: { severity?: string | null }) {
  if (!severity) return null
  return (
    <Badge variant="palette" className={severity === 'error'
      ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300'
      : 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300'}>
      {severity}
    </Badge>
  )
}

function BlockingPill({ blocking }: { blocking?: boolean | null }) {
  if (blocking === null || blocking === undefined) return null
  return (
    <Badge variant="palette" className={blocking
      ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300'
      : 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'}>
      {blocking ? 'blocking' : 'non-blocking'}
    </Badge>
  )
}

function CopyButton({ text, label = 'Copy' }: { text: string; label?: string }) {
  const toast = useToast()
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation()
        void navigator.clipboard?.writeText(text).then(() => toast.success(`${label} copied`)).catch(() => toast.error('Copy failed'))
      }}
      className="inline-flex items-center gap-1 rounded-md border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"
    >
      <Copy className="h-3 w-3" /> {label}
    </button>
  )
}

function KV({ label, children, full }: { label: string; children: React.ReactNode; full?: boolean }) {
  if (children === null || children === undefined || children === '') return null
  return (
    <div className={full ? 'col-span-2' : undefined}>
      <div className="text-[11px] font-medium uppercase tracking-wide text-slate-400">{label}</div>
      <div className="mt-0.5 text-xs text-slate-700 dark:text-slate-300">{children}</div>
    </div>
  )
}

function TestDetailDrawer({ test, onClose }: { test: QualityAssertion; onClose: () => void }) {
  const kwargs = (test.kwargs ?? {}) as Record<string, unknown>
  const meta = (test.meta ?? {}) as Record<string, unknown>
  const testMeta = (test.test_metadata ?? {}) as Record<string, unknown>
  const timing = (Array.isArray(test.timing) ? test.timing : []) as Array<Record<string, unknown>>
  const description = typeof meta.description === 'string' ? meta.description : ''
  const ruleName = String(testMeta.name ?? '') || test.assertion_type

  // Build code viewer tabs (compiled default when present).
  const codeTabs: Array<{ key: string; label: string; code: string }> = []
  const addCode = (key: string, label: string, value: unknown) => {
    if (typeof value === 'string' && value.trim() !== '') codeTabs.push({ key, label, code: value })
  }
  addCode('compiled', 'Compiled SQL', test.compiled_code)
  addCode('raw', 'Raw Code', test.raw_code)
  addCode('condition', 'Condition', kwargs.condition)
  addCode('filter', 'Filter', test.filter ?? kwargs.filter)
  addCode('source_sql', 'Source SQL', kwargs.source_sql)
  addCode('violation_sql', 'Violation SQL', kwargs.violation_sql)
  const [codeTab, setCodeTab] = useState(codeTabs[0]?.key ?? '')
  const activeCode = codeTabs.find((t) => t.key === codeTab) ?? codeTabs[0]

  // Raw metadata accordion (collapsed by default).
  const [rawOpen, setRawOpen] = useState(false)
  const rawPayload = {
    kwargs,
    test_metadata: testMeta,
    meta,
    config: test.config,
    timing,
    last_result: test.last_result,
  }

  // Esc closes the drawer.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  const originalFile = (test.original_file_path ?? '').replace(/\\/g, '/')

  return (
    <div className="fixed inset-0 z-50 flex justify-end bg-black/40" onClick={onClose} role="dialog" aria-modal="true" aria-label="Test detail">
      <div
        className="flex h-full w-full max-w-2xl flex-col overflow-hidden border-l border-slate-200 bg-white shadow-2xl dark:border-slate-700 dark:bg-slate-900"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 border-b border-slate-200 px-5 py-4 dark:border-slate-800">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-1.5">
              <h2 className="break-all text-base font-semibold">{test.alias || ruleName || test.name}</h2>
              <Badge variant="palette" className={statusBadgeClass(test.status)}>{statusLabel(test.status)}</Badge>
              {test.blocking === true && <BlockingPill blocking />}
            </div>
            <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-slate-500">
              {test.column_name ? (
                <span>Column: <code className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] text-slate-700 dark:bg-slate-800 dark:text-slate-200">{test.column_name}</code></span>
              ) : (
                <span>Table / Model</span>
              )}
              {test.dimension && (
                <Badge variant="palette" className="border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300">{test.dimension}</Badge>
              )}
              <SeverityPill severity={test.severity} />
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close test detail"
            className="rounded-md p-1.5 text-lg leading-none text-slate-500 hover:bg-slate-100 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-slate-100"
          >
            ×
          </button>
        </div>

        {/* Scrollable body */}
        <div className="flex-1 space-y-5 overflow-y-auto px-5 py-4">
          {description && (
            <p className="w-full rounded-lg border border-slate-200 bg-slate-50 px-3 py-2.5 text-sm text-slate-700 dark:border-slate-800 dark:bg-slate-950/60 dark:text-slate-300">
              {description}
            </p>
          )}

          {/* Execution summary + rule */}
          <section>
            <h3 className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-slate-400">Execution Summary</h3>
            <div className="grid grid-cols-2 gap-x-6 gap-y-3 rounded-lg border border-slate-200 p-3.5 sm:grid-cols-4 dark:border-slate-800">
              <KV label="Rule">{ruleName}</KV>
              <KV label="Level">{test.level === 'column' ? 'Column' : 'Table / Model'}</KV>
              <KV label="Failures">{test.failures ?? 0}</KV>
              <KV label="Duration">{formatDurationSeconds(test.execution_time)}</KV>
              <KV label="Last Run">
                <span title={test.last_run_at ? formatDateTime(test.last_run_at) : ''}>
                  {test.last_run_at ? relativeTime(test.last_run_at) : '—'}
                </span>
              </KV>
              <KV label="Fail calc">{test.fail_calc}</KV>
              <KV label="Warn if">{test.warn_if}</KV>
              <KV label="Error if">{test.error_if}</KV>
              {test.threshold_pct !== null && test.threshold_pct !== undefined && (
                <KV label="Threshold">{`${test.threshold_pct}%`}</KV>
              )}
              {originalFile && <KV label="Original file" full><span className="break-all font-mono text-[11px]">{originalFile}</span></KV>}
              {test.tags && test.tags.length > 0 && (
                <KV label="Tags" full>
                  <span className="flex flex-wrap gap-1">
                    {test.tags.map((t) => (
                      <Badge key={t} variant="secondary">{t}</Badge>
                    ))}
                  </span>
                </KV>
              )}
              {test.dbt_unique_id && (
                <KV label="Unique ID" full>
                  <div className="flex items-start justify-between gap-2">
                    <span className="break-all font-mono text-xs">{test.dbt_unique_id}</span>
                    <CopyButton text={test.dbt_unique_id} />
                  </div>
                </KV>
              )}
              {test.attached_node && (
                <KV label="Attached node" full>
                  <div className="flex items-start justify-between gap-2">
                    <span className="break-all font-mono text-xs">{test.attached_node}</span>
                    <CopyButton text={test.attached_node} />
                  </div>
                </KV>
              )}
            </div>
          </section>

          {/* Query / SQL tabbed viewer */}
          {codeTabs.length > 0 && activeCode && (
            <section>
              <div className="mb-2 flex items-center justify-between gap-2">
                <h3 className="text-[11px] font-semibold uppercase tracking-wide text-slate-400">Query / SQL</h3>
                <CopyButton text={activeCode.code} label="Copy" />
              </div>
              <div className="overflow-hidden rounded-lg border border-slate-200 dark:border-slate-800">
                <div className="flex flex-wrap gap-1 border-b border-slate-200 bg-slate-50 px-2 py-1.5 dark:border-slate-800 dark:bg-slate-900/60">
                  {codeTabs.map((t) => (
                    <button
                      key={t.key}
                      type="button"
                      onClick={() => setCodeTab(t.key)}
                      className={cn(
                        'rounded-md px-2.5 py-1 text-[11px] font-medium transition-colors',
                        activeCode.key === t.key
                          ? 'bg-white text-emerald-700 shadow-xs dark:bg-slate-800 dark:text-emerald-400'
                          : 'text-slate-500 hover:text-slate-800 dark:hover:text-slate-200',
                      )}
                    >
                      {t.label}
                    </button>
                  ))}
                </div>
                <pre className="max-h-72 overflow-auto bg-slate-50 p-3 font-mono text-xs leading-relaxed text-slate-700 dark:bg-slate-950 dark:text-slate-300">{activeCode.code}</pre>
              </div>
            </section>
          )}

          {/* Timing breakdown */}
          {timing.length > 0 && (
            <section>
              <h3 className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-slate-400">Timing Breakdown</h3>
              <ul className="space-y-1.5">
                {timing.map((t, i) => {
                  const name = String(t.name ?? 'step')
                  const started = t.started_at ? new Date(String(t.started_at)).getTime() : NaN
                  const completed = t.completed_at ? new Date(String(t.completed_at)).getTime() : NaN
                  const durMs = !Number.isNaN(started) && !Number.isNaN(completed) ? Math.max(0, completed - started) : null
                  return (
                    <li key={`${name}-${i}`} className="flex items-center justify-between rounded-md border border-slate-200 px-3 py-1.5 text-xs dark:border-slate-800">
                      <span className="font-medium capitalize text-slate-700 dark:text-slate-200">{name}</span>
                      <span className="tabular-nums text-slate-500">
                        {durMs !== null ? `· ${durMs < 1000 ? `${durMs} ms` : `${(durMs / 1000).toFixed(2)} s`}` : '—'}
                      </span>
                    </li>
                  )
                })}
              </ul>
            </section>
          )}

          {/* Raw metadata accordion (collapsed by default) */}
          <section className="rounded-lg border border-slate-200 dark:border-slate-800">
            <button
              type="button"
              onClick={() => setRawOpen((o) => !o)}
              aria-expanded={rawOpen}
              className="flex w-full items-center justify-between px-3 py-2 text-left text-xs font-semibold text-slate-600 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800/50"
            >
              <span>Raw metadata (JSON)</span>
              <ChevronDown className={cn('h-4 w-4 transition-transform', rawOpen && 'rotate-180')} />
            </button>
            {rawOpen && (
              <pre className="max-h-72 overflow-auto border-t border-slate-200 bg-slate-50 p-3 font-mono text-[11px] leading-relaxed dark:border-slate-800 dark:bg-slate-950">{JSON.stringify(rawPayload, null, 2)}</pre>
            )}
          </section>
        </div>
      </div>
    </div>
  )
}

export interface QualityExplorerProps {
  assetId?: string
  fqn?: string
  domain?: string
  showAssetColumn?: boolean
  extraHeader?: React.ReactNode
}

export default function QualityExplorer({ assetId, fqn, domain, showAssetColumn = false, extraHeader }: QualityExplorerProps) {
  const [dimension, setDimension] = useState('')
  const [severity, setSeverity] = useState('')
  const [blocking, setBlocking] = useState('')
  const [level, setLevel] = useState('')
  const [status, setStatus] = useState('')
  const [searchInput, setSearchInput] = useState('')
  const [search, setSearch] = useState('')
  const [pageSize, setPageSize] = useState(25)
  const [page, setPage] = useState(1)
  const [selectedId, setSelectedId] = useState<string | null>(null)

  // Reset to page 1 whenever a filter changes.
  useEffect(() => {
    setPage(1)
  }, [dimension, severity, blocking, level, status, search, pageSize, domain, fqn, assetId])

  // Debounce search input.
  useEffect(() => {
    const t = window.setTimeout(() => setSearch(searchInput.trim()), 300)
    return () => window.clearTimeout(t)
  }, [searchInput])

  // Reset all filters when switching asset.
  useEffect(() => {
    setDimension('')
    setSeverity('')
    setBlocking('')
    setLevel('')
    setStatus('')
    setSearchInput('')
    setSearch('')
    setPage(1)
    setSelectedId(null)
  }, [fqn, assetId])

  const filterParams = useMemo(
    () => ({
      domain: assetId ? undefined : domain || undefined,
      asset_id: assetId || undefined,
      fqn: !assetId ? fqn || undefined : undefined,
      dimension: dimension || undefined,
      severity: severity || undefined,
      blocking: blocking === '' ? undefined : blocking === 'true',
      level: level || undefined,
      status: status || undefined,
      q: search || undefined,
    }),
    [assetId, domain, fqn, dimension, severity, blocking, level, status, search],
  )

  const summary = useQuery({
    queryKey: ['quality-summary', filterParams],
    queryFn: () => api.qualitySummary(filterParams),
    retry: false,
  })
  const list = useQuery({
    queryKey: ['quality-assertions', filterParams, page, pageSize],
    queryFn: () => api.qualityAssertions({ ...filterParams, page, page_size: pageSize }),
    retry: false,
  })

  const assertions: QualityAssertion[] = list.data?.assertions ?? []
  const total = list.data?.total ?? 0
  const s = summary.data
  const selected = assertions.find((a) => a.id === selectedId) ?? null

  const dimensionChips = useMemo(() => {
    const byDim = new Map<string, number>()
    for (const d of s?.by_dimension ?? []) byDim.set(d.dimension ?? 'unknown', d.count ?? 0)
    const keys = new Set<string>([...DIMENSIONS, ...(s?.by_dimension ?? []).map((d) => d.dimension ?? '').filter((d) => d && d !== 'unknown')])
    return [...keys].map((d) => ({ dimension: d, count: byDim.get(d) ?? 0 }))
  }, [s])

  const statusCards: Array<{ key: string; label: string; value: string; active: boolean; tone: string; dot: string; ring: string }> = [
    { key: 'pass', label: 'Pass', value: s ? String(s.pass) : '…', active: status === 'pass', tone: 'text-emerald-600', dot: 'bg-emerald-500', ring: 'border-emerald-500' },
    { key: 'fail', label: 'Fail', value: s ? String(s.fail) : '…', active: status === 'fail', tone: 'text-rose-600', dot: 'bg-rose-500', ring: 'border-rose-500' },
    { key: 'warn', label: 'Warn', value: s ? String(s.warn) : '…', active: status === 'warn', tone: 'text-amber-600', dot: 'bg-amber-500', ring: 'border-amber-500' },
    { key: 'error', label: 'Error', value: s ? String(s.error ?? 0) : '…', active: status === 'error', tone: 'text-rose-600', dot: 'bg-rose-500', ring: 'border-rose-500' },
    { key: 'skipped', label: 'Skipped', value: s ? String(s.skipped ?? 0) : '…', active: status === 'skipped', tone: 'text-slate-500', dot: 'bg-slate-400', ring: 'border-slate-400' },
  ]

  const toggleCard = (key: string) => {
    setStatus(status === key ? '' : key)
  }

  const clearFilters = () => {
    setDimension('')
    setSeverity('')
    setBlocking('')
    setLevel('')
    setStatus('')
    setSearchInput('')
    setSearch('')
    setPage(1)
  }
  const hasFilters = Boolean(dimension || severity || blocking || level || status || search.trim())

  const passRate = s ? s.pass_rate_pct ?? 0 : 0
  const ringColor = passRate >= 80 ? 'text-emerald-500' : passRate >= 50 ? 'text-amber-500' : 'text-rose-500'
  const ringDash = 2 * Math.PI * 26
  const ringOffset = ringDash * (1 - Math.min(100, Math.max(0, passRate ?? 0)) / 100)

  const totalPages = Math.max(1, Math.ceil(total / pageSize))
  const start = total === 0 ? 0 : (page - 1) * pageSize + 1
  const end = Math.min(total, (page - 1) * pageSize + (assertions.length || 0))
  const pageNumbers = useMemo(() => {
    const out: number[] = []
    const from = Math.max(1, Math.min(page - 2, totalPages - 4))
    const to = Math.min(totalPages, from + 4)
    for (let i = from; i <= to; i++) out.push(i)
    return out
  }, [page, totalPages])


  return (
    <div className="space-y-5">
      {extraHeader}

      {/* Score cards: single uniform row — Pass Rate ring + 5 native dbt statuses */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
        <Card className="min-w-0">
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="flex items-center gap-1.5 text-xs font-medium text-slate-500">
              <span className="h-2 w-2 shrink-0 rounded-full bg-emerald-500" /> Pass Rate
            </CardTitle>
            <div className="relative h-6 w-6 shrink-0">
              <svg viewBox="0 0 64 64" className="h-6 w-6 -rotate-90">
                <circle cx="32" cy="32" r="26" fill="none" strokeWidth="8" className="stroke-slate-100 dark:stroke-slate-800" />
                <circle
                  cx="32"
                  cy="32"
                  r="26"
                  fill="none"
                  strokeWidth="8"
                  strokeLinecap="round"
                  className={ringColor}
                  stroke="currentColor"
                  strokeDasharray={ringDash}
                  strokeDashoffset={ringOffset}
                />
              </svg>
            </div>
          </CardHeader>
          <CardContent className="min-w-0">
            <div className="text-xl font-bold tabular-nums leading-6">{s ? `${passRate.toFixed(1)}%` : '…'}</div>
            <div className="mt-1 truncate text-[11px] text-slate-400">{s ? `${s.pass} / ${s.total} tests` : '\u00a0'}</div>
          </CardContent>
        </Card>

        {statusCards.map((k) => (
          <button
            key={k.key}
            type="button"
            onClick={() => toggleCard(k.key)}
            aria-pressed={k.active}
            className="min-w-0 rounded-xl text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-500/50"
          >
            <Card className={cn('h-full min-w-0 transition-colors hover:border-slate-300 dark:hover:border-slate-600', k.active && `${k.ring} ring-1 ring-current/20`)}>
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                <CardTitle className="flex items-center gap-1.5 text-xs font-medium text-slate-500">
                  <span className={cn('h-2 w-2 shrink-0 rounded-full', k.dot)} /> {k.label}
                </CardTitle>
              </CardHeader>
              <CardContent className="min-w-0">
                <div className={cn('truncate text-xl font-bold tabular-nums leading-6', k.tone)} title={k.value}>{k.value}</div>
              </CardContent>
            </Card>
          </button>
        ))}
      </div>

      {/* Dimension distribution: compact clickable pills */}
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="mr-1 text-[11px] font-semibold uppercase tracking-wide text-slate-400">Dimensions</span>
        {dimensionChips.map((d) => {
          const active = dimension === d.dimension
          return (
            <button
              key={d.dimension}
              type="button"
              onClick={() => setDimension(active ? '' : d.dimension)}
              aria-pressed={active}
              className={cn(
                'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs transition-colors',
                active
                  ? 'border-emerald-500 bg-emerald-50 text-emerald-700 dark:border-emerald-600 dark:bg-emerald-950/40 dark:text-emerald-300'
                  : 'border-slate-200 bg-white text-slate-600 hover:border-slate-300 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300',
              )}
            >
              <span className="font-medium">{d.dimension}</span>
              <span className="rounded-full bg-slate-100 px-1.5 py-0.5 text-[10px] font-semibold tabular-nums text-slate-500 dark:bg-slate-800 dark:text-slate-300">
                {d.count}
              </span>
            </button>
          )
        })}
      </div>

      {/* Compact summary strip above the filter toolbar */}
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className="inline-flex items-center gap-1.5 rounded-full border border-slate-200 bg-white px-2.5 py-1 text-slate-500 dark:border-slate-700 dark:bg-slate-900">
          Total: <span className="font-semibold tabular-nums text-slate-800 dark:text-slate-200">{s ? s.total : '…'}</span>
        </span>
        <button
          type="button"
          onClick={() => setBlocking(blocking === 'true' ? '' : 'true')}
          aria-pressed={blocking === 'true'}
          className={cn(
            'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 transition-colors',
            blocking === 'true'
              ? 'border-rose-500 bg-rose-50 text-rose-700 dark:border-rose-600 dark:bg-rose-950/40 dark:text-rose-300'
              : 'border-slate-200 bg-white text-slate-500 hover:border-slate-300 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300',
          )}
        >
          Blocking: <span className={cn('font-semibold tabular-nums', blocking === 'true' ? '' : 'text-rose-600')}>{s ? s.blocking_total ?? 0 : '…'}</span>
        </button>
        {s && (s.not_run ?? 0) > 0 && (
          <button
            type="button"
            onClick={() => setStatus(status === 'not_run' ? '' : 'not_run')}
            aria-pressed={status === 'not_run'}
            className={cn(
              'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 transition-colors',
              status === 'not_run'
                ? 'border-slate-500 bg-slate-100 text-slate-700 dark:border-slate-500 dark:bg-slate-800 dark:text-slate-200'
                : 'border-slate-200 bg-white text-slate-500 hover:border-slate-300 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300',
            )}
          >
            Not Run: <span className="font-semibold tabular-nums">{s.not_run}</span>
          </button>
        )}
      </div>

      {/* Filter toolbar */}
      <Card>
        <CardContent className="p-3 sm:p-4">
          <div className="flex flex-wrap items-center gap-2 sm:gap-3">
            <div className="min-w-[140px] flex-[1_1_150px]">
              <SelectMenu
                value={dimension}
                onValueChange={setDimension}
                ariaLabel="Filter dimension"
                className="w-full min-w-0"
                options={[{ value: '', label: 'All dimensions' }, ...DIMENSIONS.map((d) => ({ value: d, label: d }))]}
              />
            </div>
            <div className="min-w-[120px] flex-[1_1_130px]">
              <SelectMenu
                value={severity}
                onValueChange={setSeverity}
                ariaLabel="Filter severity"
                className="w-full min-w-0"
                options={[{ value: '', label: 'Any severity' }, ...SEVERITIES.map((v) => ({ value: v, label: v }))]}
              />
            </div>
            <div className="min-w-[130px] flex-[1_1_140px]">
              <SelectMenu
                value={blocking}
                onValueChange={setBlocking}
                ariaLabel="Filter blocking"
                className="w-full min-w-0"
                options={[
                  { value: '', label: 'Blocking: any' },
                  { value: 'true', label: 'Blocking: true' },
                  { value: 'false', label: 'Blocking: false' },
                ]}
              />
            </div>
            <div className="min-w-[130px] flex-[1_1_140px]">
              <SelectMenu
                value={level}
                onValueChange={setLevel}
                ariaLabel="Filter level"
                className="w-full min-w-0"
                options={[
                  { value: '', label: 'All levels' },
                  { value: 'column', label: 'Column' },
                  { value: 'model', label: 'Table / Model' },
                ]}
              />
            </div>
            <div className="min-w-[140px] flex-[1_1_150px]">
              <SelectMenu
                value={status}
                onValueChange={setStatus}
                ariaLabel="Filter status"
                className="w-full min-w-0"
                options={[{ value: '', label: 'Any status' }, ...STATUSES.map((st) => ({ value: st, label: statusLabel(st) }))]}
              />
            </div>
            <div className="relative min-w-[200px] flex-[2_1_240px]">
              <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
              <Input
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                onKeyDown={(e) => { if (e.key === 'Enter') setSearch(searchInput.trim()) }}
                placeholder="Search test name or column…"
                className="h-9 pl-9 text-sm"
                aria-label="Search test cases"
              />
            </div>
            {hasFilters && (
              <button type="button" onClick={clearFilters} className="inline-flex h-9 shrink-0 items-center gap-1 rounded-md px-2.5 text-xs font-medium text-emerald-700 hover:bg-emerald-50 dark:text-emerald-400 dark:hover:bg-emerald-950/40">
                <X className="h-3.5 w-3.5" /> Reset filters
              </button>
            )}
          </div>
        </CardContent>
      </Card>

      {list.isError && (
        <Card><CardContent className="flex items-center gap-2 p-4 text-sm text-rose-600"><TriangleAlert className="h-4 w-4" />{(list.error as Error).message}</CardContent></Card>
      )}

      {/* Test table */}
      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Test Case</th>
                  {showAssetColumn && <th className="px-3 py-2.5 font-medium">Asset</th>}
                  <th className="px-3 py-2.5 font-medium">Target</th>
                  <th className="px-3 py-2.5 font-medium">Dimension</th>
                  <th className="px-3 py-2.5 font-medium">Severity</th>
                  <th className="px-3 py-2.5 font-medium">Blocking</th>
                  <th className="px-3 py-2.5 text-right font-medium">Threshold</th>
                  <th className="px-3 py-2.5 font-medium">Status</th>
                  <th className="px-3 py-2.5 font-medium">Last Run</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {list.isLoading && [0, 1, 2, 3].map((i) => (
                  <tr key={i} className="animate-pulse">
                    <td colSpan={showAssetColumn ? 9 : 8} className="px-4 py-3"><div className="h-4 w-full rounded bg-slate-100 dark:bg-slate-800" /></td>
                  </tr>
                ))}
                {!list.isLoading && assertions.length === 0 && (
                  <tr>
                    <td colSpan={showAssetColumn ? 9 : 8} className="px-4 py-12 text-center">
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No test cases found</div>
                      <div className="mt-1 text-xs text-slate-500">Upload a dbt manifest with tests, or adjust the filters.</div>
                      {hasFilters && (
                        <button type="button" onClick={clearFilters} className="mt-3 text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                          Reset filters
                        </button>
                      )}
                    </td>
                  </tr>
                )}
                {!list.isLoading && assertions.map((t) => {
                  const rule = ((t.test_metadata as { name?: string } | undefined)?.name) || t.assertion_type
                  const active = selectedId === t.id
                  return (
                    <tr
                      key={t.id}
                      onClick={() => setSelectedId(t.id)}
                      className={cn(
                        'cursor-pointer transition-colors hover:bg-slate-50 dark:hover:bg-slate-800/40',
                        active && 'bg-emerald-50/70 hover:bg-emerald-50 dark:bg-emerald-950/30 dark:hover:bg-emerald-950/40',
                      )}
                    >
                      <td className="px-4 py-2.5">
                        <div className="font-medium text-emerald-700 dark:text-emerald-400">{rule}</div>
                        <div className="break-all text-[11px] text-slate-500">{t.name}</div>
                      </td>
                      {showAssetColumn && (
                        <td className="px-3 py-2.5">
                          <Link
                            to={`/table/${encodeURIComponent(t.asset_key)}/quality`}
                            onClick={(e) => e.stopPropagation()}
                            className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                          >
                            {t.asset_name}
                          </Link>
                          <div className="break-all font-mono text-[10px] text-slate-400">{t.asset_key}</div>
                        </td>
                      )}
                      <td className="px-3 py-2.5">
                        {t.column_name ? (
                          <code className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] dark:bg-slate-800">{t.column_name}</code>
                        ) : (
                          <span className="text-[11px] text-slate-500">Table / Model</span>
                        )}
                      </td>
                      <td className="px-3 py-2.5">
                        {t.dimension ? (
                          <Badge variant="palette" className="border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300">{t.dimension}</Badge>
                        ) : <span className="text-slate-400">—</span>}
                      </td>
                      <td className="px-3 py-2.5">{t.severity ? <SeverityPill severity={t.severity} /> : <span className="text-slate-400">—</span>}</td>
                      <td className="px-3 py-2.5">
                        {t.blocking === null || t.blocking === undefined ? <span className="text-slate-400">—</span> : <BlockingPill blocking={t.blocking} />}
                      </td>
                      <td className="px-3 py-2.5 text-right tabular-nums text-xs">{t.threshold_pct != null ? `${t.threshold_pct}%` : '—'}</td>
                      <td className="px-3 py-2.5">
                        <Badge variant="palette" className={statusBadgeClass(t.status)}>
                          {t.status === 'fail' ? <XCircle className="mr-1 h-3 w-3" /> : t.status === 'pass' ? <CheckCircle2 className="mr-1 h-3 w-3" /> : null}
                          {statusLabel(t.status)}
                        </Badge>
                      </td>
                      <td className="px-3 py-2.5 text-xs text-slate-500" title={t.last_run_at ? formatDateTime(t.last_run_at) : ''}>
                        {t.last_run_at ? relativeTime(t.last_run_at) : '—'}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>

          {/* Pagination footer */}
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-slate-100 px-4 py-3 text-xs text-slate-500 dark:border-slate-800">
            <span>
              {total === 0 ? 'Showing 0 of 0 assertions' : `Showing ${start}–${end} of ${total} assertions`}
            </span>
            <div className="flex flex-wrap items-center gap-2">
              <label className="flex items-center gap-1.5">
                Rows per page
                <SelectMenu
                  value={String(pageSize)}
                  onValueChange={(v) => setPageSize(Number(v))}
                  ariaLabel="Rows per page"
                  size="sm"
                  className="w-[80px]"
                  options={PAGE_SIZES.map((n) => ({ value: String(n), label: String(n) }))}
                />
              </label>
              <div className="flex items-center gap-1">
                <button
                  type="button"
                  disabled={page <= 1}
                  onClick={() => setPage((p) => Math.max(1, p - 1))}
                  className="inline-flex h-8 items-center rounded-md border border-slate-200 px-2.5 font-medium disabled:opacity-40 dark:border-slate-700"
                >
                  Prev
                </button>
                {pageNumbers.map((n) => (
                  <button
                    key={n}
                    type="button"
                    onClick={() => setPage(n)}
                    aria-current={page === n ? 'page' : undefined}
                    className={cn(
                      'inline-flex h-8 w-8 items-center justify-center rounded-md border font-medium tabular-nums',
                      page === n
                        ? 'border-emerald-500 bg-emerald-50 text-emerald-700 dark:border-emerald-600 dark:bg-emerald-950/40 dark:text-emerald-300'
                        : 'border-slate-200 hover:bg-slate-50 dark:border-slate-700 dark:hover:bg-slate-800',
                    )}
                  >
                    {n}
                  </button>
                ))}
                <button
                  type="button"
                  disabled={page >= totalPages}
                  onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                  className="inline-flex h-8 items-center rounded-md border border-slate-200 px-2.5 font-medium disabled:opacity-40 dark:border-slate-700"
                >
                  Next
                </button>
              </div>
            </div>
          </div>
        </CardContent>
      </Card>

      {selected && <TestDetailDrawer test={selected} onClose={() => setSelectedId(null)} />}
    </div>
  )
}

export { statusLabel as qualityStatusLabel }