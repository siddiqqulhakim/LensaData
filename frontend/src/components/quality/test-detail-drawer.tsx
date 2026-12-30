import { useEffect, useState } from 'react'
import { ChevronDown, Copy } from 'lucide-react'
import type { QualityAssertion } from '@/api/client'
import { Badge } from '@/components/ui'
import { BlockingPill, SeverityPill } from '@/components/quality/quality-pills'
import { qualityTestStatusBadgeClass, qualityTestStatusLabel } from '@/components/quality/quality-helpers'
import { useCopy } from '@/hooks/use-copy'
import { formatDurationSeconds } from '@/lib/formatters'
import { cn, formatDateTime, relativeTime } from '@/lib/utils'

function CopyButton({ text, label = 'Copy' }: { text: string; label?: string }) {
  const copy = useCopy()
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation()
        copy(text, label)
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

export function TestDetailDrawer({ test, onClose }: { test: QualityAssertion; onClose: () => void }) {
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
              <Badge variant="palette" className={qualityTestStatusBadgeClass(test.status)}>{qualityTestStatusLabel(test.status)}</Badge>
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
