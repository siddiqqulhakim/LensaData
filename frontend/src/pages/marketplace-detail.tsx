import { useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import {
  ArrowLeft,
  BarChart3,
  BookOpen,
  Copy,
  Database,
  ExternalLink,
  EyeOff,
  FileCode2,
  GitBranch,
  KeyRound,
  Search,
  Store,
  Table2,
  TriangleAlert,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { useHasPermissionAnywhere } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { SafeMarkdown } from '@/components/safe-markdown'
import LineageFlowExplorer from '@/components/lineage-flow'
import { useToast } from '@/components/toast'
import {
  domainBadgeClass,
  keyBadgeClass,
  maskedBadgeClass,
  qualityStatusBadgeClass,
  sourceOriginBadgeClass,
  typeBadgeClass,
} from '@/lib/badges'
import { formatDateTime } from '@/lib/utils'
import { ForbiddenPage } from '@/pages/errors'

type MpTab = 'overview' | 'assets' | 'dictionary' | 'sample-queries' | 'sample-data' | 'dq-metrics' | 'lineage'

const TABS: { key: MpTab; label: string }[] = [
  { key: 'overview', label: 'Overview' },
  { key: 'assets', label: 'Assets' },
  { key: 'dictionary', label: 'Data Dictionary' },
  { key: 'sample-queries', label: 'Sample Queries' },
  { key: 'sample-data', label: 'Sample Data' },
  { key: 'dq-metrics', label: 'DQ Metrics' },
  { key: 'lineage', label: 'Lineage' },
]

export default function MarketplaceDetailPage() {
  const { slug = '', tab: rawTab } = useParams<{ slug: string; tab?: string }>()
  const navigate = useNavigate()
  const toast = useToast()
  const canAccessCatalog = useHasPermissionAnywhere('metadata:read')
  const [dictSearch, setDictSearch] = useState('')

  const tab: MpTab = TABS.some((t) => t.key === rawTab) ? (rawTab as MpTab) : 'overview'
  const setTab = (next: MpTab) => navigate(`/marketplace/${encodeURIComponent(slug)}/${next}`, { replace: true })

  const detail = useQuery({
    queryKey: ['marketplace-product-detail', slug],
    queryFn: () => api.marketplaceProductDetail(slug),
    enabled: Boolean(slug),
    retry: false,
  })

  const lineageQuery = useQuery({
    queryKey: ['marketplace-product-lineage', slug],
    queryFn: () => api.marketplaceProductLineage(slug),
    enabled: Boolean(slug) && tab === 'lineage',
    retry: false,
  })

  const sampleDataQuery = useQuery({
    queryKey: ['marketplace-product-sample-data', slug],
    queryFn: () => api.marketplaceProductSampleData(slug),
    enabled: Boolean(slug) && tab === 'sample-data',
    retry: false,
  })

  const filteredDictionary = useMemo(() => {
    const q = dictSearch.trim().toLowerCase()
    const list = detail.data?.dictionary ?? []
    if (!q) return list
    return list
      .map((asset) => ({
        ...asset,
        columns: asset.columns.filter(
          (c) =>
            c.name.toLowerCase().includes(q) ||
            (c.description || '').toLowerCase().includes(q) ||
            (c.data_type || '').toLowerCase().includes(q) ||
            asset.asset_name.toLowerCase().includes(q),
        ),
      }))
      .filter((a) => a.columns.length > 0 || a.asset_name.toLowerCase().includes(q) || a.asset_fqn.toLowerCase().includes(q))
  }, [detail.data, dictSearch])

  if (detail.isError) {
    if (detail.error instanceof ApiError && detail.error.status === 403) return <ForbiddenPage />
    return (
      <div className="space-y-4">
        <Link to="/marketplace" className="inline-flex items-center gap-1 text-sm text-emerald-700 hover:underline dark:text-emerald-400">
          <ArrowLeft className="h-4 w-4" /> Back to Marketplace
        </Link>
        <Card>
          <CardContent className="flex items-center gap-2 p-6 text-sm text-rose-600">
            <TriangleAlert className="h-4 w-4" /> Data Product not found.
          </CardContent>
        </Card>
      </div>
    )
  }

  if (detail.isLoading || !detail.data) {
    return (
      <div className="space-y-4">
        <div className="h-6 w-40 animate-pulse rounded bg-slate-200 dark:bg-slate-800" />
        <Card><CardContent className="h-44 animate-pulse p-6"><span className="sr-only">Loading</span></CardContent></Card>
      </div>
    )
  }

  const prod = detail.data
  const firstAssetFqn = prod.assets[0]?.fqn
  const copySql = (sql: string) => {
    void navigator.clipboard?.writeText(sql).then(() => toast.success('SQL copied')).catch(() => toast.error('Copy failed'))
  }
  const attrEntries = Object.entries(prod.definition.data_attributes ?? {}).filter(([, v]) => v !== null && v !== undefined && v !== '')

  return (
    <div className="space-y-5">
      <Link to="/marketplace" className="inline-flex items-center gap-1 text-xs font-medium text-slate-500 hover:text-emerald-700 dark:hover:text-emerald-400">
        <ArrowLeft className="h-3.5 w-3.5" /> Back to Marketplace
      </Link>

      {/* Header */}
      <Card>
        <CardContent className="space-y-4 p-6">
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <Store className="h-5 w-5 text-emerald-600" />
                <h1 className="text-xl font-bold tracking-tight">{prod.definition.title}</h1>
                <Badge variant="palette" className={qualityStatusBadgeClass(prod.dq_metrics.status)}>
                  DQ {prod.dq_metrics.overall_score_pct != null ? `${prod.dq_metrics.overall_score_pct.toFixed(1)}%` : prod.dq_metrics.status}
                </Badge>
              </div>
              {prod.definition.subtitle && <p className="text-sm text-slate-500">{prod.definition.subtitle}</p>}
              <div className="flex flex-wrap items-center gap-2 pt-1">
                {prod.domain_slug && (
                  <Badge variant="palette" className={domainBadgeClass(prod.domain_slug)}>
                    {prod.domain_name || prod.domain_slug}
                  </Badge>
                )}
                <Badge variant="palette" className="border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300">
                  Source: {prod.source_system === 'snowflake_tag_fallback' ? 'Snowflake Tag Fallback' : 'Snowflake Listing'}
                </Badge>
                {(prod.definition.categories ?? []).map((c) => (
                  <Badge key={c} variant="outline" className="!text-[11px]">{c}</Badge>
                ))}
              </div>
            </div>
            {canAccessCatalog && firstAssetFqn && (
              <Link to={`/table/${encodeURIComponent(firstAssetFqn)}/schema`}>
                <Button variant="outline" size="sm">
                  <ExternalLink className="h-3.5 w-3.5" /> Open in Catalog
                </Button>
              </Link>
            )}
          </div>

          <div className="flex flex-wrap gap-x-6 gap-y-2 border-t border-slate-100 pt-3 text-xs text-slate-500 dark:border-slate-800">
            <span><strong className="text-slate-700 dark:text-slate-200">Owner:</strong> {prod.definition.owner_name || '—'}</span>
            <span><strong className="text-slate-700 dark:text-slate-200">Approver:</strong> {prod.definition.approver_contact || '—'}</span>
            <span><strong className="text-slate-700 dark:text-slate-200">Support:</strong> {prod.definition.support_contact || '—'}</span>
            <span><strong className="text-slate-700 dark:text-slate-200">Assets:</strong> {prod.assets.length}</span>
            {prod.definition.published_on && (
              <span><strong className="text-slate-700 dark:text-slate-200">Published:</strong> {formatDateTime(prod.definition.published_on)}</span>
            )}
          </div>
        </CardContent>
      </Card>

      {/* Tabs */}
      <div className="flex flex-wrap gap-1 border-b border-slate-200 dark:border-slate-800" role="tablist">
        {TABS.map((t) => (
          <button
            key={t.key}
            type="button"
            role="tab"
            aria-selected={tab === t.key}
            onClick={() => setTab(t.key)}
            className={`border-b-2 px-3.5 py-2 text-xs font-medium transition-colors ${
              tab === t.key
                ? 'border-emerald-600 text-emerald-700 dark:border-emerald-400 dark:text-emerald-300'
                : 'border-transparent text-slate-500 hover:text-slate-800 dark:hover:text-slate-200'
            }`}
          >
            {t.label}
          </button>
        ))}
      </div>

      {/* Tab 1: Overview */}
      {tab === 'overview' && (
        <div className="grid gap-4 lg:grid-cols-3">
          <div className="space-y-4 lg:col-span-2">
            <Card>
              <CardHeader className="pb-2"><CardTitle className="text-base">Data Definition</CardTitle></CardHeader>
              <CardContent>
                {prod.definition.description ? (
                  <SafeMarkdown content={prod.definition.description} />
                ) : (
                  <p className="text-sm italic text-slate-400">No description provided in the Snowflake Listing manifest.</p>
                )}
              </CardContent>
            </Card>
            {prod.definition.business_needs.length > 0 && (
              <Card>
                <CardHeader className="pb-2"><CardTitle className="text-base">Business Needs</CardTitle></CardHeader>
                <CardContent>
                  <ul className="list-disc space-y-1.5 pl-5 text-sm text-slate-700 dark:text-slate-300">
                    {prod.definition.business_needs.map((b, idx) => <li key={idx}>{b}</li>)}
                  </ul>
                </CardContent>
              </Card>
            )}
            {prod.dictionary.length > 0 && (
              <Card>
                <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                  <CardTitle className="text-base">Data Dictionary ({prod.dictionary.length} objects)</CardTitle>
                  <button type="button" onClick={() => setTab('dictionary')} className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                    View full dictionary →
                  </button>
                </CardHeader>
                <CardContent className="space-y-2">
                  {prod.dictionary.slice(0, 6).map((obj) => (
                    <div key={obj.asset_fqn} className="flex items-center justify-between rounded-md border border-slate-100 px-3 py-2 text-xs dark:border-slate-800">
                      <div className="min-w-0">
                        <div className="truncate font-mono font-medium">{obj.asset_name}</div>
                        <div className="truncate font-mono text-[10px] text-slate-400">{obj.asset_fqn}</div>
                      </div>
                      <span className="shrink-0 text-[11px] text-slate-500">
                        {obj.columns.length > 0 ? `${obj.columns.length} cols` : 'Listed object'}
                      </span>
                    </div>
                  ))}
                </CardContent>
              </Card>
            )}
            {prod.sample_queries.length > 0 && (
              <Card>
                <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                  <CardTitle className="text-base">Quick Start Examples ({prod.sample_queries.length})</CardTitle>
                  <button type="button" onClick={() => setTab('sample-queries')} className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                    View all queries →
                  </button>
                </CardHeader>
                <CardContent className="space-y-3">
                  {prod.sample_queries.slice(0, 2).map((sq) => (
                    <div key={sq.id} className="space-y-1.5 rounded-lg border border-slate-200 p-3 dark:border-slate-800">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-semibold">{sq.title}</span>
                        <Button variant="outline" size="sm" onClick={() => copySql(sq.sql_text)}>
                          <Copy className="h-3 w-3" /> Copy SQL
                        </Button>
                      </div>
                      {sq.description && <p className="text-xs text-slate-500">{sq.description}</p>}
                      <pre className="max-h-40 overflow-auto rounded bg-slate-50 p-2 font-mono text-[11px] text-slate-700 dark:bg-slate-950 dark:text-slate-300">
                        {sq.sql_text}
                      </pre>
                    </div>
                  ))}
                </CardContent>
              </Card>
            )}
          </div>
          <div className="space-y-4">
            <Card>
              <CardHeader className="pb-2"><CardTitle className="text-sm">Product Snapshot</CardTitle></CardHeader>
              <CardContent className="grid grid-cols-2 gap-3 text-xs">
                <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
                  <div className="text-slate-400">DQ Score</div>
                  <div className="mt-0.5 text-lg font-bold tabular-nums">
                    {prod.dq_metrics.overall_score_pct != null ? `${prod.dq_metrics.overall_score_pct.toFixed(1)}%` : '—'}
                  </div>
                </div>
                <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
                  <div className="text-slate-400">Member Assets</div>
                  <div className="mt-0.5 text-lg font-bold tabular-nums">{prod.assets.length}</div>
                </div>
                <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
                  <div className="text-slate-400">Sample Queries</div>
                  <div className="mt-0.5 text-lg font-bold tabular-nums">{prod.sample_queries.length}</div>
                </div>
                <div className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
                  <div className="text-slate-400">Lineage Nodes</div>
                  <div className="mt-0.5 text-lg font-bold tabular-nums">{prod.lineage_summary.node_count}</div>
                </div>
              </CardContent>
            </Card>
            {attrEntries.length > 0 && (
              <Card>
                <CardHeader className="pb-2"><CardTitle className="text-sm">Data Attributes</CardTitle></CardHeader>
                <CardContent className="space-y-2 text-xs">
                  {attrEntries.map(([k, v]) => (
                    <div key={k} className="flex items-start justify-between gap-2">
                      <span className="capitalize text-slate-400">{k.replace(/_/g, ' ')}</span>
                      <span className="text-right font-medium text-slate-700 dark:text-slate-200">
                        {typeof v === 'object' ? JSON.stringify(v) : String(v)}
                      </span>
                    </div>
                  ))}
                </CardContent>
              </Card>
            )}
          </div>
        </div>
      )}

      {/* Tab 2: Assets */}
      {tab === 'assets' && (
        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="flex items-center gap-2 text-base">
              <Database className="h-4 w-4 text-emerald-600" /> Member Assets ({prod.assets.length})
            </CardTitle>
          </CardHeader>
          <CardContent className="p-0">
            {prod.assets.length === 0 ? (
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
                    {prod.assets.map((a) => (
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
                          <Badge variant="outline" className="capitalize !text-[10px]">{a.role}</Badge>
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
      )}

      {/* Tab 3: Data Dictionary */}
      {tab === 'dictionary' && (
        <div className="space-y-4">
          <div className="relative max-w-md">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
            <Input
              value={dictSearch}
              onChange={(e) => setDictSearch(e.target.value)}
              placeholder="Filter columns by name, type, or description…"
              className="pl-8"
            />
          </div>
          {filteredDictionary.length === 0 ? (
            <Card><CardContent className="p-6 text-sm text-slate-500">No dictionary columns match your search.</CardContent></Card>
          ) : (
            filteredDictionary.map((group) => (
              <Card key={group.asset_id || group.asset_fqn}>
                <CardHeader className="pb-2">
                  <CardTitle className="flex items-center justify-between text-sm">
                    <span className="font-mono">{group.asset_name}</span>
                    <span className="font-mono text-[11px] font-normal text-slate-400">{group.asset_fqn}</span>
                  </CardTitle>
                </CardHeader>
                <CardContent className="p-0">
                  {group.columns.length === 0 ? (
                    <p className="border-t border-slate-100 px-4 py-3 text-xs text-slate-500 dark:border-slate-800">
                      Featured object declared in Snowflake Listing Data Dictionary. Mount/scan this database into LensaData Catalog to inspect full column schemas.
                    </p>
                  ) : (
                  <div className="overflow-x-auto">
                    <table className="w-full text-left text-xs">
                      <thead className="border-y border-slate-200 bg-slate-50 text-[11px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                        <tr>
                          <th className="px-4 py-2">Column</th>
                          <th className="px-4 py-2">Data Type</th>
                          <th className="px-4 py-2">Description</th>
                          <th className="px-4 py-2">Glossary Terms</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                        {group.columns.map((c) => (
                          <tr key={c.name}>
                            <td className="px-4 py-2 font-mono font-medium">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span>{c.name}</span>
                                {c.is_primary_key && (
                                  <Badge variant="palette" className={`${keyBadgeClass} !px-1 !py-0 !text-[9px]`}>
                                    <KeyRound className="mr-0.5 inline h-2.5 w-2.5" /> PK
                                  </Badge>
                                )}
                                {c.is_masked && (
                                  <Badge variant="palette" className={`${maskedBadgeClass} !px-1 !py-0 !text-[9px]`}>
                                    <EyeOff className="mr-0.5 inline h-2.5 w-2.5" /> Masked
                                  </Badge>
                                )}
                              </div>
                            </td>
                            <td className="px-4 py-2 font-mono text-slate-500">{c.data_type || '—'}</td>
                            <td className="px-4 py-2 text-slate-600 dark:text-slate-300">{c.description || '—'}</td>
                            <td className="px-4 py-2">
                              <div className="flex flex-wrap gap-1">
                                {c.glossary_terms.map((gt) => (
                                  <Badge key={gt.id} variant="outline" className="inline-flex items-center gap-1 !text-[10px]">
                                    <BookOpen className="h-2.5 w-2.5" /> {gt.name}
                                  </Badge>
                                ))}
                                {c.glossary_terms.length === 0 && <span className="text-slate-400">—</span>}
                              </div>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                  )}
                </CardContent>
              </Card>
            ))
          )}
        </div>
      )}

      {/* Tab 4: Sample Queries */}
      {tab === 'sample-queries' && (
        <div className="space-y-4">
          {prod.sample_queries.length === 0 ? (
            <Card><CardContent className="p-6 text-sm text-slate-500">No usage examples or public sample queries available for this product.</CardContent></Card>
          ) : (
            prod.sample_queries.map((sq) => (
              <Card key={sq.id}>
                <CardHeader className="flex flex-row items-start justify-between gap-3 space-y-0 pb-2">
                  <div>
                    <CardTitle className="flex items-center gap-2 text-sm">
                      <FileCode2 className="h-4 w-4 text-emerald-600" /> {sq.title}
                      <Badge variant="outline" className="!text-[10px]">
                        {sq.source === 'snowflake_listing' ? 'Snowflake Listing' : sq.source}
                      </Badge>
                    </CardTitle>
                    {sq.description && <p className="mt-1 text-xs text-slate-500">{sq.description}</p>}
                  </div>
                  <Button variant="outline" size="sm" onClick={() => copySql(sq.sql_text)}>
                    <Copy className="h-3.5 w-3.5" /> Copy SQL
                  </Button>
                </CardHeader>
                <CardContent>
                  <pre className="max-h-72 overflow-auto rounded-lg border border-slate-200 bg-slate-50 p-3 font-mono text-xs text-slate-700 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-300">
                    {sq.sql_text}
                  </pre>
                </CardContent>
              </Card>
            ))
          )}
        </div>
      )}

      {/* Tab 5: Sample Data */}
      {tab === 'sample-data' && (
        <div className="space-y-4">
          {sampleDataQuery.isLoading && <Card><CardContent className="p-6 text-sm text-slate-500">Loading redacted sample data…</CardContent></Card>}
          {!sampleDataQuery.isLoading && (sampleDataQuery.data?.assets ?? []).length === 0 && (
            <Card><CardContent className="p-6 text-sm text-slate-500">No primary assets with sample data available.</CardContent></Card>
          )}
          {(sampleDataQuery.data?.assets ?? []).map((entry) => {
            const sd = entry.sample_data
            return (
              <Card key={entry.asset_id}>
                <CardHeader className="pb-2">
                  <CardTitle className="flex flex-wrap items-center justify-between gap-2 text-sm">
                    <span className="inline-flex items-center gap-1.5 font-mono">
                      <Table2 className="h-4 w-4 text-emerald-600" /> {entry.name}
                    </span>
                    <span className="text-xs font-normal text-slate-500">
                      {sd.has_sample_data ? `${sd.row_count_sampled} sampled rows` : 'Not sampled'}
                    </span>
                  </CardTitle>
                </CardHeader>
                <CardContent>
                  {!sd.has_sample_data ? (
                    <p className="text-xs text-slate-500">Sample data has not been captured for this asset yet.</p>
                  ) : (
                    <div className="space-y-2.5">
                      {sd.redacted_columns.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
                          <EyeOff className="h-3.5 w-3.5 shrink-0" />
                          <span>Sensitive / masked columns automatically redacted:</span>
                          {sd.redacted_columns.map((c) => (
                            <Badge key={c} variant="palette" className={`${maskedBadgeClass} font-mono !text-[10px]`}>{c}</Badge>
                          ))}
                        </div>
                      )}
                      <div className="overflow-x-auto rounded-lg border border-slate-200 dark:border-slate-800">
                        <table className="w-full text-left text-xs">
                          <thead className="border-b border-slate-200 bg-slate-50 font-mono text-[11px] dark:border-slate-800 dark:bg-slate-900">
                            <tr>
                              {sd.columns.map((c) => (
                                <th key={c.name} className="whitespace-nowrap px-3 py-2">
                                  <div className="flex items-center gap-1">
                                    <span>{c.name}</span>
                                    {c.redacted && (
                                      <Badge variant="palette" className={`${maskedBadgeClass} !px-1 !py-0 !text-[9px]`}>Redacted</Badge>
                                    )}
                                  </div>
                                </th>
                              ))}
                            </tr>
                          </thead>
                          <tbody className="divide-y divide-slate-100 font-mono text-[11px] dark:divide-slate-800">
                            {sd.rows.map((row, rIdx) => (
                              <tr key={rIdx}>
                                {sd.columns.map((c) => {
                                  const v = row[c.name]
                                  return (
                                    <td key={c.name} className={`whitespace-nowrap px-3 py-1.5 ${c.redacted ? 'text-amber-700 dark:text-amber-300' : ''}`}>
                                      {v === null || v === undefined ? <span className="text-slate-400">NULL</span> : typeof v === 'object' ? JSON.stringify(v) : String(v)}
                                    </td>
                                  )
                                })}
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    </div>
                  )}
                </CardContent>
              </Card>
            )
          })}
        </div>
      )}

      {/* Tab 6: DQ Metrics */}
      {tab === 'dq-metrics' && (
        <div className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-3">
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Overall Product DQ Score</div>
                <div className="mt-1 text-2xl font-bold tabular-nums">
                  {prod.dq_metrics.overall_score_pct != null ? `${prod.dq_metrics.overall_score_pct.toFixed(1)}%` : '—'}
                </div>
                <div className="mt-1">
                  <Badge variant="palette" className={qualityStatusBadgeClass(prod.dq_metrics.status)}>{prod.dq_metrics.status}</Badge>
                </div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Dimensions Measured</div>
                <div className="mt-1 text-2xl font-bold tabular-nums">{prod.dq_metrics.by_dimension.length}</div>
                <div className="mt-1 text-[11px] text-slate-400">From materialized DQ_CURRENT_SCORE</div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-slate-500">Last Computed</div>
                <div className="mt-1 text-sm font-semibold">
                  {prod.dq_metrics.computed_at ? formatDateTime(prod.dq_metrics.computed_at) : '—'}
                </div>
                <div className="mt-1 text-[11px] text-slate-400">{prod.dq_metrics.by_asset.length} scored assets</div>
              </CardContent>
            </Card>
          </div>

          {prod.dq_metrics.by_dimension.length > 0 && (
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="flex items-center gap-2 text-sm">
                  <BarChart3 className="h-4 w-4 text-emerald-600" /> Score by Dimension
                </CardTitle>
              </CardHeader>
              <CardContent className="flex flex-wrap gap-2">
                {prod.dq_metrics.by_dimension.map((d) => (
                  <div key={d.dimension} className="inline-flex items-center gap-2 rounded-lg border border-slate-200 px-3 py-2 text-xs dark:border-slate-800">
                    <span className="font-medium capitalize">{d.dimension}</span>
                    <span className="font-mono font-bold tabular-nums">{d.score_pct != null ? `${d.score_pct.toFixed(1)}%` : '—'}</span>
                    <Badge variant="palette" className={`${qualityStatusBadgeClass(d.status)} !text-[10px]`}>{d.status}</Badge>
                    <span className="text-[11px] text-slate-400">({d.tests_passed}/{d.tests_total})</span>
                  </div>
                ))}
              </CardContent>
            </Card>
          )}

          <Card>
            <CardHeader className="pb-2"><CardTitle className="text-sm">Score by Member Asset</CardTitle></CardHeader>
            <CardContent className="p-0">
              {prod.dq_metrics.by_asset.length === 0 ? (
                <p className="p-6 text-sm text-slate-500">No DQ_CURRENT_SCORE entries recorded for member assets yet.</p>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full text-left text-xs">
                    <thead className="border-b border-slate-200 bg-slate-50 text-[11px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                      <tr>
                        <th className="px-4 py-2">Asset</th>
                        <th className="px-4 py-2 text-right">Score %</th>
                        <th className="px-4 py-2">Status</th>
                        <th className="px-4 py-2 text-right">Passed / Total</th>
                        <th className="px-4 py-2">Source</th>
                        <th className="px-4 py-2">Computed At</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                      {prod.dq_metrics.by_asset.map((a) => (
                        <tr key={a.asset_id}>
                          <td className="px-4 py-2 font-medium">{a.asset_name}</td>
                          <td className="px-4 py-2 text-right font-mono font-semibold tabular-nums">
                            {a.score_pct != null ? `${a.score_pct.toFixed(1)}%` : '—'}
                          </td>
                          <td className="px-4 py-2">
                            <Badge variant="palette" className={qualityStatusBadgeClass(a.status)}>{a.status}</Badge>
                          </td>
                          <td className="px-4 py-2 text-right font-mono tabular-nums">{a.tests_passed} / {a.tests_total}</td>
                          <td className="px-4 py-2">
                            <Badge variant="palette" className={sourceOriginBadgeClass(a.source_system)}>{a.source_system}</Badge>
                          </td>
                          <td className="px-4 py-2 text-slate-500">{formatDateTime(a.computed_at)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      {/* Tab 7: Lineage */}
      {tab === 'lineage' && (
        <div className="space-y-4">
          {lineageQuery.isLoading && <Card><CardContent className="p-6 text-sm text-slate-500">Loading product lineage graph…</CardContent></Card>}
          {!lineageQuery.isLoading && lineageQuery.data && lineageQuery.data.graph.nodes.length > 0 ? (
            <LineageFlowExplorer
              graph={lineageQuery.data.graph}
              focusAssetId={lineageQuery.data.focus_asset_id}
              consumerMode={!canAccessCatalog}
              onOpenAsset={
                canAccessCatalog
                  ? (aid) => {
                      const node = lineageQuery.data?.graph.nodes.find((n) => n.id === aid)
                      if (node?.asset_key) navigate(`/table/${encodeURIComponent(node.asset_key)}/lineage`)
                    }
                  : undefined
              }
            />
          ) : !lineageQuery.isLoading ? (
            <Card>
              <CardContent className="flex items-center gap-2 p-6 text-sm text-slate-500">
                <GitBranch className="h-4 w-4" /> No lineage graph recorded for this Data Product yet.
              </CardContent>
            </Card>
          ) : null}
        </div>
      )}
    </div>
  )
}
