import { useMemo, useState } from 'react'
import { Check, ChevronDown, ChevronRight, Copy, Download, Maximize2, Minimize2, Search } from 'lucide-react'
import type { IngestionRunLogEntry } from '@/api/client'
import { useToast } from '@/components/toast'

export type LogViewEntry = {
  id?: number
  ts?: string
  level: string
  logger?: string
  message: string
  extra?: Record<string, unknown>
}

type LevelFilter = 'info+' | 'warning' | 'error' | 'debug' | 'all'

const LEVEL_ORDER: Record<string, number> = { debug: 0, info: 1, warning: 2, error: 3 }

const LEVEL_PILL: Record<string, string> = {
  debug: 'bg-slate-700/60 text-slate-300',
  info: 'bg-sky-500/20 text-sky-300',
  warning: 'bg-amber-500/20 text-amber-300',
  error: 'bg-rose-500/20 text-rose-300',
}

const LEVEL_LABEL: Record<string, string> = {
  debug: 'DEBUG',
  info: 'INFO',
  warning: 'WARN',
  error: 'ERROR',
}

const FILTER_TABS: { key: LevelFilter; label: string }[] = [
  { key: 'info+', label: 'INFO+' },
  { key: 'warning', label: 'WARNING' },
  { key: 'error', label: 'ERROR' },
  { key: 'debug', label: 'DEBUG' },
  { key: 'all', label: 'ALL' },
]

function normalizeLevel(level?: string | null): string {
  const l = (level ?? 'info').toLowerCase()
  if (l === 'warn') return 'warning'
  return l in LEVEL_ORDER ? l : 'info'
}

function matchesFilter(level: string, filter: LevelFilter): boolean {
  const n = LEVEL_ORDER[normalizeLevel(level)] ?? 1
  switch (filter) {
    case 'info+':
      return n >= 1
    case 'warning':
      return n >= 2
    case 'error':
      return n >= 3
    case 'debug':
      return n === 0
    default:
      return true
  }
}

function fmtTs(ts?: string): string {
  if (!ts) return '—'
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ts
  return d.toLocaleTimeString(undefined, { hour12: false }) + '.' + String(d.getMilliseconds()).padStart(3, '0')
}

function extraText(extra?: Record<string, unknown>): string {
  if (!extra || Object.keys(extra).length === 0) return ''
  return Object.entries(extra)
    .map(([k, v]) => `${k}=${typeof v === 'string' ? v : JSON.stringify(v)}`)
    .join('  ')
}

function lineText(e: LogViewEntry): string {
  const extra = extraText(e.extra)
  return `${e.ts ?? ''} [${normalizeLevel(e.level).toUpperCase()}] ${e.message}${e.logger ? ` (${e.logger})` : ''}${extra ? ' ' + extra : ''}`
}

/**
 * Structured log viewer (DataHub/OpenMetadata style).
 * Defaults to INFO+ so debug query traces don't drown important events.
 * Search, copy, download, expand height, and per-row expand (SQL/JSON detail).
 */
export function StructuredLogViewer({
  entries,
  emptyLabel = 'No log entries yet.',
  live = false,
  filename = 'run.log',
  defaultFilter = 'info+',
  maxHeightClass = 'max-h-[420px]',
  note,
  allEntries,
}: {
  entries: LogViewEntry[]
  emptyLabel?: string
  live?: boolean
  filename?: string
  defaultFilter?: LevelFilter
  maxHeightClass?: string
  /** Small hint shown in the header (e.g. "Showing latest 1000 of 3500 logs"). */
  note?: string
  /** When provided, Download fetches/uses this full log set instead of the given entries. */
  allEntries?: () => Promise<LogViewEntry[]>
}) {
  const toast = useToast()
  const [filter, setFilter] = useState<LevelFilter>(defaultFilter)
  const [search, setSearch] = useState('')
  const [copied, setCopied] = useState(false)
  const [tall, setTall] = useState(false)
  const [downloading, setDownloading] = useState(false)
  const [expanded, setExpanded] = useState<Set<string>>(new Set())

  const counts = useMemo(() => {
    const c: Record<LevelFilter, number> = { 'info+': 0, warning: 0, error: 0, debug: 0, all: 0 }
    for (const e of entries) {
      const lvl = normalizeLevel(e.level)
      const n = LEVEL_ORDER[lvl]
      c.all++
      if (lvl === 'debug') c.debug++
      if (n >= 1) c['info+']++
      if (n >= 2) c.warning++
      if (n >= 3) c.error++
    }
    return c
  }, [entries])

  const visible = useMemo(() => {
    const q = search.trim().toLowerCase()
    return entries.filter((e) => {
      if (!matchesFilter(e.level, filter)) return false
      if (!q) return true
      const hay = `${e.message} ${e.logger ?? ''} ${extraText(e.extra)}`.toLowerCase()
      return hay.includes(q)
    })
  }, [entries, filter, search])

  const copyVisible = () => {
    const text = visible.map(lineText).join('\n')
    void navigator.clipboard?.writeText(text)
    setCopied(true)
    window.setTimeout(() => setCopied(false), 1500)
    toast.success(`Copied ${visible.length} log ${visible.length === 1 ? 'line' : 'lines'}`)
  }

  const saveFile = (list: LogViewEntry[]) => {
    const text = list.map(lineText).join('\n')
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename.endsWith('.log') ? filename : `${filename}.log`
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
  }

  const downloadVisible = async () => {
    if (!allEntries) {
      saveFile(visible)
      return
    }
    setDownloading(true)
    try {
      const full = await allEntries()
      // Apply the same level/search filter to the full log; default filter ALL when downloading all.
      const q = search.trim().toLowerCase()
      const levelFilter = filter === 'info+' ? 'all' : filter
      const filtered = full.filter((e) => {
        if (!matchesFilter(e.level, levelFilter)) return false
        if (!q) return true
        const hay = `${e.message} ${e.logger ?? ''} ${extraText(e.extra)}`.toLowerCase()
        return hay.includes(q)
      })
      saveFile(filtered)
      toast.success(`Downloaded ${filtered.length} log ${filtered.length === 1 ? 'line' : 'lines'}`)
    } catch (err) {
      toast.error(`Failed to load full log: ${err instanceof Error ? err.message : String(err)}`)
    } finally {
      setDownloading(false)
    }
  }

  const toggleRow = (key: string) =>
    setExpanded((prev) => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })

  const emptyForFilter =
    filter === 'error'
      ? 'No error logs for this run.'
      : filter === 'warning'
        ? 'No warning logs for this run.'
        : search.trim()
          ? 'No logs match your search.'
          : entries.length === 0
            ? emptyLabel
            : `No ${FILTER_TABS.find((t) => t.key === filter)?.label ?? ''} logs for this run.`

  return (
    <div className="overflow-hidden rounded-lg border border-slate-800 bg-slate-950 text-slate-200">
      {/* Header bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 bg-slate-900 px-2.5 py-2">
        <div className="flex flex-wrap items-center gap-1">
          {FILTER_TABS.map((t) => (
            <button
              key={t.key}
              type="button"
              onClick={() => setFilter(t.key)}
              className={`rounded px-2 py-0.5 text-[10px] font-semibold tracking-wide transition-colors ${
                filter === t.key ? 'bg-slate-700 text-white' : 'text-slate-400 hover:bg-slate-800 hover:text-slate-200'
              }`}
            >
              {t.label}
              <span className="ml-1 opacity-70">{counts[t.key]}</span>
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {live && (
            <span className="flex items-center gap-1 text-[10px] text-emerald-400">
              <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-emerald-400" /> live
            </span>
          )}
          {note && <span className="text-[10px] text-slate-500">{note}</span>}
          <div className="relative">
            <Search className="pointer-events-none absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-slate-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Filter logs…"
              aria-label="Filter logs"
              className="h-7 w-[160px] rounded border border-slate-700 bg-slate-950 pl-6 pr-2 text-[11px] text-slate-200 placeholder:text-slate-500 focus:border-emerald-500 focus:outline-none"
            />
          </div>
          <button
            type="button"
            onClick={copyVisible}
            disabled={visible.length === 0}
            className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-[10px] font-medium text-slate-300 hover:bg-slate-800 disabled:opacity-40"
            title="Copy visible log lines"
          >
            {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
            {copied ? 'Copied' : 'Copy'}
          </button>
          <button
            type="button"
            onClick={() => { void downloadVisible() }}
            disabled={downloading || (visible.length === 0 && !allEntries)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-[10px] font-medium text-slate-300 hover:bg-slate-800 disabled:opacity-40"
            title={allEntries ? 'Download complete log (all entries for this run)' : 'Download visible log lines'}
          >
            <Download className={`h-3 w-3${downloading ? ' animate-bounce' : ''}`} /> {downloading ? 'Loading…' : 'Download'}
          </button>
          <button
            type="button"
            onClick={() => setTall((v) => !v)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-[10px] font-medium text-slate-300 hover:bg-slate-800"
            title={tall ? 'Collapse height' : 'Expand height'}
            aria-label={tall ? 'Collapse log viewer' : 'Expand log viewer'}
          >
            {tall ? <Minimize2 className="h-3 w-3" /> : <Maximize2 className="h-3 w-3" />}
          </button>
        </div>
      </div>

      {/* Rows */}
      <div className={`${tall ? 'max-h-[80vh]' : maxHeightClass} overflow-auto font-mono text-[12px] leading-relaxed`}>
        {visible.length === 0 ? (
          <div className="px-3 py-5 text-center text-slate-500">{emptyForFilter}</div>
        ) : (
          visible.map((e, idx) => {
            const key = `${e.id ?? idx}-${idx}`
            const level = normalizeLevel(e.level)
            const extra = extraText(e.extra)
            const isSql = e.message === 'sql_query' && typeof e.extra?.sql === 'string'
            const open = expanded.has(key)
            const sqlText = isSql ? String(e.extra?.sql ?? '') : ''
            const otherExtra = e.extra ? Object.fromEntries(Object.entries(e.extra).filter(([k]) => !(isSql && k === 'sql'))) : {}
            return (
              <div key={key} className="border-b border-slate-800/70 last:border-0">
                <button
                  type="button"
                  onClick={() => toggleRow(key)}
                  aria-expanded={open}
                  className="flex w-full items-center gap-2 px-2.5 py-1 text-left hover:bg-slate-900/60"
                >
                  {open ? (
                    <ChevronDown className="h-3 w-3 shrink-0 text-slate-500" />
                  ) : (
                    <ChevronRight className="h-3 w-3 shrink-0 text-slate-500" />
                  )}
                  <span className="shrink-0 tabular-nums text-slate-500">{fmtTs(e.ts)}</span>
                  <span className={`w-[56px] shrink-0 rounded text-center text-[10px] font-semibold ${LEVEL_PILL[level] ?? LEVEL_PILL.info}`}>
                    {LEVEL_LABEL[level] ?? 'INFO'}
                  </span>
                  <span className="shrink-0 font-semibold text-slate-100">{e.message}</span>
                  {e.logger ? <span className="hidden shrink-0 text-[11px] text-slate-500 lg:inline">{e.logger}</span> : null}
                  <span className="min-w-0 flex-1 truncate text-slate-300">{isSql ? sqlText : extra}</span>
                </button>
                {open && (
                  <div className="border-t border-slate-800/50 bg-slate-900/40 px-9 py-2">
                    {isSql ? (
                      <div className="space-y-2">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-[10px] font-semibold uppercase tracking-wider text-slate-500">SQL</span>
                          <button
                            type="button"
                            onClick={() => {
                              void navigator.clipboard?.writeText(sqlText)
                              toast.success('SQL copied')
                            }}
                            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] text-slate-300 hover:bg-slate-800"
                          >
                            <Copy className="h-3 w-3" /> Copy SQL
                          </button>
                        </div>
                        <pre className="overflow-x-auto whitespace-pre rounded border border-slate-800 bg-slate-950 p-2 text-[11px] text-slate-300">{sqlText}</pre>
                        {Object.keys(otherExtra).length > 0 && (
                          <pre className="overflow-x-auto whitespace-pre text-[11px] text-slate-400">{JSON.stringify(otherExtra, null, 2)}</pre>
                        )}
                      </div>
                    ) : (
                      <pre className="overflow-x-auto whitespace-pre text-[11px] text-slate-300">{JSON.stringify(e.extra ?? {}, null, 2)}</pre>
                    )}
                  </div>
                )}
              </div>
            )
          })
        )}
      </div>
    </div>
  )
}

export type { IngestionRunLogEntry }
