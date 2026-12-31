import { lazy, Suspense } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { ArrowLeft, ExternalLink, GitBranch, Store, TriangleAlert } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { NAV_PERMS, useHasAnyPermission } from '@/hooks/auth'
import { useCopy } from '@/hooks/use-copy'
import { Badge, Button, Card, CardContent } from '@/components/ui'
import { MarketplaceAssetsTab } from '@/components/marketplace/assets-tab'
import { MarketplaceDictionaryTab } from '@/components/marketplace/dictionary-tab'
import { MarketplaceDqMetricsTab } from '@/components/marketplace/dq-metrics-tab'
import { MarketplaceOverviewTab } from '@/components/marketplace/overview-tab'
import { MarketplaceSampleDataTab } from '@/components/marketplace/sample-data-tab'
import { MarketplaceSampleQueriesTab } from '@/components/marketplace/sample-queries-tab'
import { DocumentationTab } from '@/components/documentation/documentation-tab'
import { domainBadgeClass, qualityStatusBadgeClass } from '@/lib/badges'
import { formatDateTime } from '@/lib/utils'
import { ForbiddenPage } from '@/pages/errors'

const LineageFlowExplorer = lazy(() => import('@/components/lineage-flow'))

type MpTab = 'overview' | 'assets' | 'dictionary' | 'sample-queries' | 'sample-data' | 'dq-metrics' | 'lineage' | 'documentation'

const TABS: { key: MpTab; label: string }[] = [
  { key: 'overview', label: 'Overview' },
  { key: 'assets', label: 'Assets' },
  { key: 'dictionary', label: 'Data Dictionary' },
  { key: 'sample-queries', label: 'Sample Queries' },
  { key: 'sample-data', label: 'Sample Data' },
  { key: 'dq-metrics', label: 'DQ Metrics' },
  { key: 'lineage', label: 'Lineage' },
  { key: 'documentation', label: 'Documentation' },
]

export default function MarketplaceDetailPage() {
  const { slug = '', tab: rawTab } = useParams<{ slug: string; tab?: string }>()
  const navigate = useNavigate()
  const copy = useCopy()
  const canMarketplace = useHasAnyPermission(NAV_PERMS.marketplace)
  const canAccessCatalog = useHasAnyPermission(NAV_PERMS.explore)
  const canSampleData = useHasAnyPermission(['marketplace:sample_data:read', 'admin:manage'])
  const canLineage = useHasAnyPermission(['marketplace:lineage:read', 'admin:manage'])
  const canDocs = useHasAnyPermission(['marketplace_docs:read', 'admin:manage'])

  const visibleTabs = TABS.filter((t) => {
    if (t.key === 'sample-data') return canSampleData
    if (t.key === 'lineage') return canLineage
    if (t.key === 'documentation') return canDocs
    return true
  })

  const tab: MpTab = visibleTabs.some((t) => t.key === rawTab) ? (rawTab as MpTab) : 'overview'
  const setTab = (next: MpTab) => navigate(`/marketplace/${encodeURIComponent(slug)}/${next}`, { replace: true })

  const detail = useQuery({
    queryKey: ['marketplace-product-detail', slug],
    queryFn: () => api.marketplaceProductDetail(slug),
    enabled: Boolean(slug) && canMarketplace,
    retry: false,
  })

  const lineageQuery = useQuery({
    queryKey: ['marketplace-product-lineage', slug],
    queryFn: () => api.marketplaceProductLineage(slug),
    enabled: Boolean(slug) && canMarketplace && canLineage && tab === 'lineage',
    retry: false,
  })

  const sampleDataQuery = useQuery({
    queryKey: ['marketplace-product-sample-data', slug],
    queryFn: () => api.marketplaceProductSampleData(slug),
    enabled: Boolean(slug) && canMarketplace && canSampleData && tab === 'sample-data',
    retry: false,
  })

  if (!canMarketplace) return <ForbiddenPage />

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
  const copySql = (sql: string) => copy(sql, 'SQL')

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
        {visibleTabs.map((t) => (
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

      {tab === 'overview' && <MarketplaceOverviewTab prod={prod} onOpenTab={setTab} onCopySql={copySql} />}
      {tab === 'assets' && <MarketplaceAssetsTab assets={prod.assets} canAccessCatalog={canAccessCatalog} />}
      {tab === 'dictionary' && <MarketplaceDictionaryTab dictionary={prod.dictionary} />}
      {tab === 'sample-queries' && <MarketplaceSampleQueriesTab queries={prod.sample_queries} onCopySql={copySql} />}
      {tab === 'sample-data' && <MarketplaceSampleDataTab isLoading={sampleDataQuery.isLoading} data={sampleDataQuery.data} />}
      {tab === 'dq-metrics' && <MarketplaceDqMetricsTab dqMetrics={prod.dq_metrics} />}
      {tab === 'documentation' && (
        <DocumentationTab
          targetType="data_product"
          targetSlug={slug}
          knownAssets={prod.assets
            .filter((a) => Boolean(a.id && a.fqn))
            .map((a) => ({ name: a.name, fqn: a.fqn }))}
        />
      )}

      {tab === 'lineage' && (
        <div className="space-y-4">
          {lineageQuery.isLoading && <Card><CardContent className="p-6 text-sm text-slate-500">Loading product lineage graph…</CardContent></Card>}
          {!lineageQuery.isLoading && lineageQuery.data && lineageQuery.data.graph.nodes.length > 0 ? (
            <Suspense fallback={<div className="p-6 text-sm text-slate-500">Loading lineage graph…</div>}>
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
            </Suspense>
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
