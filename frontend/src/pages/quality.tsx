import { lazy, Suspense, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { BarChart3, CheckCircle2, ChevronLeft, ChevronRight, Plus, Search } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { useAuth, useHasPermissionAnywhere } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import Modal from '@/components/modal'
import { ForbiddenPage } from '@/pages/errors'
import { qualityStatusBadgeClass, sourceOriginBadgeClass } from '@/lib/badges'
import { formatDateTime } from '@/lib/utils'

const QualityExplorer = lazy(() => import('@/components/quality-explorer'))

const TYPES = ['freshness', 'row_count_min', 'not_null', 'unique', 'schema_drift', 'custom']
const STATUSES = ['pass', 'fail', 'warn', 'error', 'skipped', 'not_run', 'unknown']
const DIMENSIONS = ['', 'completeness', 'uniqueness', 'validity', 'accuracy', 'consistency', 'timeliness']
const SCORE_DIMENSIONS = ['', 'overall', 'completeness', 'uniqueness', 'validity', 'accuracy', 'consistency', 'timeliness', 'general']
const SCORE_STATUSES = ['', 'pass', 'warn', 'fail', 'error', 'not_run']
const SCORE_SOURCES = ['', 'dbt', 'manual', 'snowflake_dq_table']

function sourceLabel(src: string): string {
  switch (src) {
    case 'dbt':
      return 'dbt'
    case 'manual':
      return 'Manual'
    case 'snowflake_dq_table':
      return 'Snowflake DQ'
    default:
      return src
  }
}

function scoreColor(pct: number | null | undefined): string {
  if (pct == null) return 'text-slate-400'
  if (pct >= 90) return 'text-emerald-600 dark:text-emerald-400'
  if (pct >= 70) return 'text-amber-600 dark:text-amber-400'
  return 'text-rose-600 dark:text-rose-400'
}

export default function QualityPage() {
  const { me } = useAuth()
  const canRead = useHasPermissionAnywhere('metadata:read')
  const canWrite = useHasPermissionAnywhere('metadata:write')
  const readDomains = me?.domain_permissions.filter((d) => d.permissions.includes('metadata:read')) ?? []

  const [searchParams, setSearchParams] = useSearchParams()
  const activeTab = searchParams.get('tab') === 'assertions' ? 'assertions' : 'scores'
  const setTab = (tab: 'scores' | 'assertions') => {
    const next = new URLSearchParams(searchParams)
    if (tab === 'scores') next.delete('tab')
    else next.set('tab', tab)
    setSearchParams(next, { replace: true })
  }

  const [domain, setDomain] = useState('')
  const [service, setService] = useState('')
  const [dataProduct, setDataProduct] = useState('')
  const [dimension, setDimension] = useState('overall')
  const [status, setStatus] = useState('')
  const [sourceSystem, setSourceSystem] = useState('')
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const pageSize = 25

  const queryClient = useQueryClient()
  const [open, setOpen] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [form, setForm] = useState({
    asset_id: '', column_name: '', assertion_type: 'freshness', name: '', status: 'not_run',
    dimension: '', severity: '', blocking: 'false', threshold_pct: '',
  })

  const catalogSummary = useQuery({
    queryKey: ['catalog-summary-quality-filters'],
    queryFn: () => api.catalogSummary(),
    enabled: canRead || readDomains.length > 0,
    retry: false,
  })

  const servicesList = useQuery({
    queryKey: ['services-quality-filters'],
    queryFn: () => api.services({ limit: 100 }),
    enabled: (canRead || readDomains.length > 0) && activeTab === 'scores',
    retry: false,
  })

  const qualitySummary = useQuery({
    queryKey: ['quality-summary', { domain, service }],
    queryFn: () => api.qualitySummary({ domain: domain || undefined, service: service || undefined }),
    enabled: (canRead || readDomains.length > 0) && activeTab === 'scores',
    retry: false,
  })

  const scoresQuery = useQuery({
    queryKey: ['quality-scores', { domain, service, dataProduct, dimension, status, sourceSystem, q, page, pageSize }],
    queryFn: () =>
      api.qualityScores({
        domain: domain || undefined,
        service: service || undefined,
        data_product_code: dataProduct.trim() || undefined,
        dimension: dimension || undefined,
        status: status || undefined,
        source_system: sourceSystem || undefined,
        q: q.trim() || undefined,
        page,
        page_size: pageSize,
      }),
    enabled: (canRead || readDomains.length > 0) && activeTab === 'scores',
    retry: false,
  })

  const assets = useQuery({
    queryKey: ['quality-assets-picker'],
    queryFn: () => api.catalogAssets({ limit: 200 }),
    enabled: canWrite && open,
    retry: false,
  })
  const create = useMutation({
    mutationFn: () =>
      api.qualityCreate({
        asset_id: form.asset_id,
        column_name: form.column_name.trim() || undefined,
        assertion_type: form.assertion_type,
        name: form.name.trim(),
        status: form.status,
        dimension: form.dimension || undefined,
        severity: form.severity || undefined,
        blocking: form.blocking === '' ? undefined : form.blocking === 'true',
        threshold_pct: form.threshold_pct === '' ? undefined : Number(form.threshold_pct),
      }),
    onSuccess: async () => {
      setOpen(false)
      setError(null)
      setForm({ asset_id: '', column_name: '', assertion_type: 'freshness', name: '', status: 'not_run', dimension: '', severity: '', blocking: 'false', threshold_pct: '' })
      await queryClient.invalidateQueries({ queryKey: ['quality-assertions'] })
      await queryClient.invalidateQueries({ queryKey: ['quality-summary'] })
      await queryClient.invalidateQueries({ queryKey: ['quality-scores'] })
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  if (!canRead && readDomains.length === 0) return <ForbiddenPage />

  const domainOptions = [
    { value: '', label: 'All domains' },
    ...(catalogSummary.data?.by_domain ?? []).map((d) => ({ value: d.domain_slug, label: d.domain_name || d.domain_slug })),
  ]
  const serviceOptions = [
    { value: '', label: 'All services' },
    ...(servicesList.data?.services ?? []).map((s) => ({ value: s.name, label: s.display_name || s.name })),
  ]

  const scoreItems = scoresQuery.data?.items ?? []
  const totalScores = scoresQuery.data?.total ?? 0
  const totalPages = Math.max(1, Math.ceil(totalScores / pageSize))

  const statusCounts = scoreItems.reduce(
    (acc, item) => {
      acc[item.status] = (acc[item.status] ?? 0) + 1
      return acc
    },
    {} as Record<string, number>,
  )

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Data Quality</h1>
          <p className="text-sm text-slate-500">Materialized DQ current scores (dbt source of truth) and granular quality assertions across all domains.</p>
        </div>
        {canWrite && (
          <Button onClick={() => { setError(null); setOpen(true) }}>
            <Plus className="h-4 w-4" /> New Assertion
          </Button>
        )}
      </div>

      {/* Tab switcher */}
      <div className="inline-flex rounded-full bg-slate-100 p-1 dark:bg-slate-800" role="tablist" aria-label="Quality views">
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'scores'}
          onClick={() => setTab('scores')}
          className={`inline-flex items-center gap-1.5 rounded-full px-4 py-1.5 text-xs font-medium transition-colors ${
            activeTab === 'scores'
              ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-700 dark:text-slate-100'
              : 'text-slate-600 hover:text-slate-900 dark:text-slate-300'
          }`}
        >
          <BarChart3 className="h-3.5 w-3.5" /> Current Scores (DQ_CURRENT_SCORE)
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'assertions'}
          onClick={() => setTab('assertions')}
          className={`inline-flex items-center gap-1.5 rounded-full px-4 py-1.5 text-xs font-medium transition-colors ${
            activeTab === 'assertions'
              ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-700 dark:text-slate-100'
              : 'text-slate-600 hover:text-slate-900 dark:text-slate-300'
          }`}
        >
          <CheckCircle2 className="h-3.5 w-3.5" /> Assertions
        </button>
      </div>

      {activeTab === 'assertions' ? (
        <Suspense fallback={<div className="p-6 text-sm text-slate-500">Loading quality assertions…</div>}>
          <QualityExplorer showAssetColumn />
        </Suspense>
      ) : (
        <div className="space-y-4">
          {/* KPI Strip */}
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Avg DQ Score (Overall)</div>
                <div className={`mt-1 text-2xl font-bold tabular-nums ${scoreColor(qualitySummary.data?.dq_score_avg_pct)}`}>
                  {qualitySummary.data?.dq_score_avg_pct != null ? `${qualitySummary.data.dq_score_avg_pct.toFixed(1)}%` : '—'}
                </div>
                <div className="mt-0.5 text-[11px] text-slate-400">
                  {qualitySummary.data?.scored_assets_total ?? 0} scored assets
                </div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Matching Rows</div>
                <div className="mt-1 text-2xl font-bold tabular-nums">{totalScores}</div>
                <div className="mt-0.5 text-[11px] text-slate-400">dimension: {dimension || 'all'}</div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Pass (Page)</div>
                <div className="mt-1 text-2xl font-bold tabular-nums text-emerald-600 dark:text-emerald-400">{statusCounts.pass ?? 0}</div>
                <div className="mt-0.5 text-[11px] text-slate-400">Passing checks</div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Warn (Page)</div>
                <div className="mt-1 text-2xl font-bold tabular-nums text-amber-600 dark:text-amber-400">{statusCounts.warn ?? 0}</div>
                <div className="mt-0.5 text-[11px] text-slate-400">Warnings present</div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Fail / Error (Page)</div>
                <div className="mt-1 text-2xl font-bold tabular-nums text-rose-600 dark:text-rose-400">
                  {(statusCounts.fail ?? 0) + (statusCounts.error ?? 0)}
                </div>
                <div className="mt-0.5 text-[11px] text-slate-400">Needs attention</div>
              </CardContent>
            </Card>
          </div>

          {/* Filters */}
          <Card>
            <CardContent className="p-4">
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-4 xl:grid-cols-7">
                <div className="relative xl:col-span-2">
                  <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
                  <Input
                    value={q}
                    onChange={(e) => { setQ(e.target.value); setPage(1) }}
                    placeholder="Search asset FQN or name…"
                    className="pl-8"
                  />
                </div>
                <SelectMenu
                  value={domain}
                  onValueChange={(v) => { setDomain(v); setPage(1) }}
                  ariaLabel="Domain filter"
                  options={domainOptions}
                />
                <SelectMenu
                  value={service}
                  onValueChange={(v) => { setService(v); setPage(1) }}
                  ariaLabel="Service filter"
                  options={serviceOptions}
                />
                <SelectMenu
                  value={dimension}
                  onValueChange={(v) => { setDimension(v); setPage(1) }}
                  ariaLabel="Dimension filter"
                  options={SCORE_DIMENSIONS.map((d) => ({ value: d, label: d ? `Dim: ${d}` : 'All dimensions' }))}
                />
                <SelectMenu
                  value={status}
                  onValueChange={(v) => { setStatus(v); setPage(1) }}
                  ariaLabel="Status filter"
                  options={SCORE_STATUSES.map((s) => ({ value: s, label: s ? `Status: ${s}` : 'All statuses' }))}
                />
                <SelectMenu
                  value={sourceSystem}
                  onValueChange={(v) => { setSourceSystem(v); setPage(1) }}
                  ariaLabel="Source system filter"
                  options={SCORE_SOURCES.map((s) => ({ value: s, label: s ? sourceLabel(s) : 'All sources' }))}
                />
              </div>
              <div className="mt-2.5 flex flex-wrap items-center gap-2">
                <Input
                  value={dataProduct}
                  onChange={(e) => { setDataProduct(e.target.value); setPage(1) }}
                  placeholder="Filter data_product_code…"
                  className="h-8 w-56 text-xs"
                />
                {(domain || service || dataProduct || dimension !== 'overall' || status || sourceSystem || q) && (
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      setDomain(''); setService(''); setDataProduct(''); setDimension('overall'); setStatus(''); setSourceSystem(''); setQ(''); setPage(1)
                    }}
                  >
                    Reset filters
                  </Button>
                )}
              </div>
            </CardContent>
          </Card>

          {/* Table */}
          <Card>
            <CardContent className="p-0">
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-slate-200 bg-slate-50 text-[11px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                    <tr>
                      <th className="px-4 py-2.5">Asset</th>
                      <th className="px-4 py-2.5">Data Product</th>
                      <th className="px-4 py-2.5">Dimension</th>
                      <th className="px-4 py-2.5 text-right">Score %</th>
                      <th className="px-4 py-2.5">Status</th>
                      <th className="px-4 py-2.5 text-right">Exec / Pass / Fail</th>
                      <th className="px-4 py-2.5">Source</th>
                      <th className="px-4 py-2.5">Computed At</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                    {scoresQuery.isLoading && (
                      <tr><td colSpan={8} className="px-4 py-8 text-center text-slate-500">Loading current DQ scores…</td></tr>
                    )}
                    {!scoresQuery.isLoading && scoreItems.length === 0 && (
                      <tr><td colSpan={8} className="px-4 py-8 text-center text-slate-500">No DQ scores match the current filters.</td></tr>
                    )}
                    {scoreItems.map((row) => {
                      const executed = row.tests_passed + row.tests_failed + row.tests_warned + row.tests_error
                      return (
                        <tr key={row.id} className="hover:bg-slate-50/70 dark:hover:bg-slate-800/40">
                          <td className="px-4 py-2.5">
                            <Link
                              to={`/table/${encodeURIComponent(row.asset_fqn)}/quality`}
                              className="font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                            >
                              {row.asset_name || row.asset_fqn}
                            </Link>
                            <div className="max-w-xs truncate font-mono text-[10px] text-slate-400" title={row.asset_fqn}>
                              {row.asset_fqn}
                            </div>
                          </td>
                          <td className="px-4 py-2.5">
                            {row.data_product_code ? (
                              <Badge variant="outline" className="font-mono !text-[10px]">{row.data_product_code}</Badge>
                            ) : <span className="text-slate-400">—</span>}
                          </td>
                          <td className="px-4 py-2.5 font-medium capitalize">{row.dimension}</td>
                          <td className={`px-4 py-2.5 text-right font-semibold tabular-nums ${scoreColor(row.score_pct)}`}>
                            {row.score_pct != null ? `${row.score_pct.toFixed(1)}%` : '—'}
                          </td>
                          <td className="px-4 py-2.5">
                            <Badge variant="palette" className={qualityStatusBadgeClass(row.status)}>{row.status}</Badge>
                          </td>
                          <td className="px-4 py-2.5 text-right font-mono tabular-nums text-slate-600 dark:text-slate-300">
                            {executed} / <span className="text-emerald-600 dark:text-emerald-400">{row.tests_passed}</span> / <span className="text-rose-600 dark:text-rose-400">{row.tests_failed + row.tests_error}</span>
                          </td>
                          <td className="px-4 py-2.5">
                            <Badge variant="palette" className={sourceOriginBadgeClass(row.source_system)}>{sourceLabel(row.source_system)}</Badge>
                          </td>
                          <td className="px-4 py-2.5 text-slate-500">{formatDateTime(row.computed_at)}</td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>

              {/* Pagination */}
              {totalScores > pageSize && (
                <div className="flex items-center justify-between border-t border-slate-100 px-4 py-2.5 text-xs text-slate-500 dark:border-slate-800">
                  <span>
                    Page {page} of {totalPages} ({totalScores} rows)
                  </span>
                  <div className="flex items-center gap-1.5">
                    <Button variant="outline" size="sm" disabled={page <= 1} onClick={() => setPage((p) => Math.max(1, p - 1))}>
                      <ChevronLeft className="h-3.5 w-3.5" /> Prev
                    </Button>
                    <Button variant="outline" size="sm" disabled={page >= totalPages} onClick={() => setPage((p) => Math.min(totalPages, p + 1))}>
                      Next <ChevronRight className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      <Modal title="New Quality Assertion" open={open} onClose={() => setOpen(false)}>
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Asset *</label>
            <SelectMenu
              value={form.asset_id}
              onValueChange={(v) => setForm({ ...form, asset_id: v })}
              ariaLabel="Asset"
              placeholder="Select asset…"
              options={[{ value: '', label: 'Select asset…' }, ...(assets.data?.assets ?? []).map((a) => ({ value: a.id, label: `${a.name} (${a.asset_key})` }))]}
            />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Assertion type</label>
              <SelectMenu
                value={form.assertion_type}
                onValueChange={(v) => setForm({ ...form, assertion_type: v })}
                ariaLabel="Assertion type"
                options={TYPES.map((t) => ({ value: t, label: t }))}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Status</label>
              <SelectMenu
                value={form.status}
                onValueChange={(v) => setForm({ ...form, status: v })}
                ariaLabel="Status"
                options={STATUSES.map((s) => ({ value: s, label: s }))}
              />
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
              <Input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="e.g. id_not_null" />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Column (optional)</label>
              <Input value={form.column_name} onChange={(e) => setForm({ ...form, column_name: e.target.value })} placeholder="e.g. id" />
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Dimension</label>
              <SelectMenu
                value={form.dimension}
                onValueChange={(v) => setForm({ ...form, dimension: v })}
                ariaLabel="Dimension"
                options={DIMENSIONS.map((d) => ({ value: d, label: d || '—' }))}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Severity</label>
              <SelectMenu
                value={form.severity}
                onValueChange={(v) => setForm({ ...form, severity: v })}
                ariaLabel="Severity"
                options={[{ value: '', label: '—' }, { value: 'error', label: 'error' }, { value: 'warn', label: 'warn' }]}
              />
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Blocking</label>
              <SelectMenu
                value={form.blocking}
                onValueChange={(v) => setForm({ ...form, blocking: v })}
                ariaLabel="Blocking"
                options={[{ value: 'false', label: 'false' }, { value: 'true', label: 'true' }]}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Threshold %</label>
              <Input type="number" value={form.threshold_pct} onChange={(e) => setForm({ ...form, threshold_pct: e.target.value })} placeholder="e.g. 95" />
            </div>
          </div>
          {error && <p className="text-sm text-rose-600">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setOpen(false)}>Cancel</Button>
            <Button disabled={!form.asset_id || !form.name.trim() || create.isPending} onClick={() => create.mutate()}>Create</Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
