import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import {
  ChevronLeft,
  ChevronRight,
  Database,
  LayoutGrid,
  List,
  Search,
  Sparkles,
  Store,
  User,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { MarketplaceProductCard } from '@/api/client'
import { NAV_PERMS, useHasAnyPermission } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { domainBadgeClass, qualityStatusBadgeClass } from '@/lib/badges'
import { formatDateTime } from '@/lib/utils'
import { ForbiddenPage } from '@/pages/errors'

const DQ_STATUSES = ['', 'pass', 'warn', 'fail', 'error', 'not_run']
const SOURCES = [
  { value: '', label: 'All sources' },
  { value: 'snowflake_marketplace', label: 'Snowflake Marketplace' },
  { value: 'snowflake_tag_fallback', label: 'Tag Fallback' },
]

function sourceBadge(src: string) {
  if (src === 'snowflake_tag_fallback') {
    return (
      <Badge variant="palette" className="border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
        Tag Fallback
      </Badge>
    )
  }
  return (
    <Badge variant="palette" className="border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300">
      Snowflake Marketplace
    </Badge>
  )
}

export default function MarketplacePage() {
  const canMarketplace = useHasAnyPermission(NAV_PERMS.marketplace)
  const canIngest = useHasAnyPermission(NAV_PERMS.ingestion)
  const [q, setQ] = useState('')
  const [domain, setDomain] = useState('')
  const [category, setCategory] = useState('')
  const [dqStatus, setDqStatus] = useState('')
  const [sourceSystem, setSourceSystem] = useState('')
  const [viewMode, setViewMode] = useState<'grid' | 'list'>('grid')
  const [page, setPage] = useState(1)
  const pageSize = 24

  const listQuery = useQuery({
    queryKey: ['marketplace-products', { q, domain, category, dqStatus, sourceSystem, page, pageSize }],
    queryFn: () =>
      api.marketplaceProducts({
        q: q.trim() || undefined,
        domain: domain || undefined,
        category: category || undefined,
        dq_status: dqStatus || undefined,
        source_system: sourceSystem || undefined,
        page,
        page_size: pageSize,
      }),
    enabled: canMarketplace,
    retry: false,
  })

  // Unfiltered facet sample for building domain/category options gracefully.
  const facetQuery = useQuery({
    queryKey: ['marketplace-products-facets'],
    queryFn: () => api.marketplaceProducts({ page: 1, page_size: 100 }),
    enabled: canMarketplace,
    retry: false,
  })

  const { domainOptions, categoryOptions } = useMemo(() => {
    const domMap = new Map<string, string>()
    const catSet = new Set<string>()
    for (const p of facetQuery.data?.items ?? []) {
      if (p.domain_slug) domMap.set(p.domain_slug, p.domain_name || p.domain_slug)
      for (const c of p.categories ?? []) {
        if (c) catSet.add(c)
      }
    }
    return {
      domainOptions: [
        { value: '', label: 'All domains' },
        ...[...domMap.entries()]
          .sort((a, b) => a[1].localeCompare(b[1]))
          .map(([value, label]) => ({ value, label })),
      ],
      categoryOptions: [
        { value: '', label: 'All categories' },
        ...[...catSet].sort().map((c) => ({ value: c, label: c })),
      ],
    }
  }, [facetQuery.data])

  const items = listQuery.data?.items ?? []
  const total = listQuery.data?.total ?? 0
  const totalPages = Math.max(1, Math.ceil(total / pageSize))
  const lastSynced = listQuery.data?.last_synced_at
  const hasFilters = Boolean(q || domain || category || dqStatus || sourceSystem)

  if (!canMarketplace || (listQuery.isError && listQuery.error instanceof ApiError && listQuery.error.status === 403)) {
    return <ForbiddenPage />
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <Store className="h-6 w-6 text-emerald-600" /> Data Product Marketplace
          </h1>
          <p className="mt-0.5 text-sm text-slate-500">
            Synced from Snowflake Internal Marketplace
            {lastSynced ? ` · Last synced ${formatDateTime(lastSynced)}` : ''}
          </p>
        </div>
        <div className="inline-flex rounded-full bg-slate-100 p-1 dark:bg-slate-800" role="group" aria-label="Layout view">
          <button
            type="button"
            onClick={() => setViewMode('grid')}
            className={`inline-flex h-8 items-center gap-1 rounded-full px-3 text-xs font-medium ${
              viewMode === 'grid' ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-700 dark:text-slate-100' : 'text-slate-500'
            }`}
          >
            <LayoutGrid className="h-3.5 w-3.5" /> Grid
          </button>
          <button
            type="button"
            onClick={() => setViewMode('list')}
            className={`inline-flex h-8 items-center gap-1 rounded-full px-3 text-xs font-medium ${
              viewMode === 'list' ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-700 dark:text-slate-100' : 'text-slate-500'
            }`}
          >
            <List className="h-3.5 w-3.5" /> List
          </button>
        </div>
      </div>

      {/* Search & Facets */}
      <Card>
        <CardContent className="p-4">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-6">
            <div className="relative lg:col-span-2">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
              <Input
                value={q}
                onChange={(e) => { setQ(e.target.value); setPage(1) }}
                placeholder="Search data products by title, description, or listing…"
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
              value={category}
              onValueChange={(v) => { setCategory(v); setPage(1) }}
              ariaLabel="Category filter"
              options={categoryOptions}
            />
            <SelectMenu
              value={dqStatus}
              onValueChange={(v) => { setDqStatus(v); setPage(1) }}
              ariaLabel="DQ status filter"
              options={DQ_STATUSES.map((s) => ({ value: s, label: s ? `DQ: ${s}` : 'All DQ statuses' }))}
            />
            <SelectMenu
              value={sourceSystem}
              onValueChange={(v) => { setSourceSystem(v); setPage(1) }}
              ariaLabel="Source filter"
              options={SOURCES}
            />
          </div>
          {hasFilters && (
            <div className="mt-2.5 flex items-center justify-between text-xs text-slate-500">
              <span>{total} product{total === 1 ? '' : 's'} found</span>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => { setQ(''); setDomain(''); setCategory(''); setDqStatus(''); setSourceSystem(''); setPage(1) }}
              >
                Reset filters
              </Button>
            </div>
          )}
        </CardContent>
      </Card>

      {listQuery.isLoading ? (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {[1, 2, 3].map((n) => (
            <Card key={n}><CardContent className="h-44 animate-pulse p-5"><span className="sr-only">Loading</span></CardContent></Card>
          ))}
        </div>
      ) : items.length === 0 ? (
        <Card>
          <CardContent className="flex flex-col items-center justify-center gap-3 p-10 text-center">
            <Sparkles className="h-8 w-8 text-slate-400" />
            <div className="text-base font-semibold">
              {hasFilters ? 'No Data Products match your filters' : 'No Snowflake Internal Marketplace Listings Yet'}
            </div>
            <p className="max-w-lg text-sm text-slate-500">
              {hasFilters
                ? 'Try clearing or adjusting your search query and facet filters.'
                : 'Data Products in LensaData are synced automatically from Snowflake Internal Marketplace / Organizational Listings (SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE / SHOW LISTINGS). Ensure your Snowflake service has Organizational Listings enabled and run ingestion from Settings → Ingestion.'}
            </p>
            {canIngest && !hasFilters && (
              <Link to="/settings/ingestion" className="text-sm font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                Configure Snowflake Ingestion →
              </Link>
            )}
          </CardContent>
        </Card>
      ) : viewMode === 'grid' ? (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {items.map((p) => (
            <ProductGridCard key={p.id} product={p} />
          ))}
        </div>
      ) : (
        <Card>
          <CardContent className="divide-y divide-slate-100 p-0 dark:divide-slate-800">
            {items.map((p) => (
              <Link
                key={p.id}
                to={`/marketplace/${encodeURIComponent(p.slug)}`}
                className="flex flex-wrap items-center justify-between gap-4 px-5 py-4 transition-colors hover:bg-slate-50 dark:hover:bg-slate-800/40"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="truncate text-sm font-semibold text-slate-900 dark:text-slate-100">{p.title}</span>
                    {p.domain_slug && (
                      <Badge variant="palette" className={`${domainBadgeClass(p.domain_slug)} !text-[10px]`}>
                        {p.domain_name || p.domain_slug}
                      </Badge>
                    )}
                    {sourceBadge(p.source_system)}
                  </div>
                  {p.subtitle && <p className="mt-1 line-clamp-1 text-xs text-slate-500">{p.subtitle}</p>}
                  <div className="mt-1.5 flex flex-wrap items-center gap-3 text-[11px] text-slate-500">
                    <span className="inline-flex items-center gap-1"><Database className="h-3 w-3" /> {p.asset_count} assets</span>
                    {p.owner_name && <span className="inline-flex items-center gap-1"><User className="h-3 w-3" /> {p.owner_name}</span>}
                    {p.published_on && <span>Published {formatDateTime(p.published_on)}</span>}
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  <Badge variant="palette" className={qualityStatusBadgeClass(p.dq_status)}>
                    DQ {p.dq_overall_score_pct != null ? `${p.dq_overall_score_pct.toFixed(1)}%` : p.dq_status}
                  </Badge>
                </div>
              </Link>
            ))}
          </CardContent>
        </Card>
      )}

      {total > pageSize && (
        <div className="flex items-center justify-between text-xs text-slate-500">
          <span>Page {page} of {totalPages} ({total} products)</span>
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
    </div>
  )
}

function ProductGridCard({ product: p }: { product: MarketplaceProductCard }) {
  return (
    <Link to={`/marketplace/${encodeURIComponent(p.slug)}`} className="block h-full">
      <Card className="flex h-full flex-col transition-all hover:border-emerald-400 hover:shadow-md dark:hover:border-emerald-600">
        <CardContent className="flex flex-1 flex-col gap-3 p-5">
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <h3 className="line-clamp-1 text-base font-semibold text-slate-900 dark:text-slate-100">{p.title}</h3>
              {p.subtitle && <p className="mt-0.5 line-clamp-2 text-xs text-slate-500">{p.subtitle}</p>}
            </div>
            <Badge variant="palette" className={`${qualityStatusBadgeClass(p.dq_status)} shrink-0 !text-[10px]`}>
              DQ {p.dq_overall_score_pct != null ? `${p.dq_overall_score_pct.toFixed(0)}%` : p.dq_status}
            </Badge>
          </div>

          <div className="flex flex-wrap gap-1.5">
            {p.domain_slug && (
              <Badge variant="palette" className={`${domainBadgeClass(p.domain_slug)} !text-[10px]`}>
                {p.domain_name || p.domain_slug}
              </Badge>
            )}
            {sourceBadge(p.source_system)}
            {(p.categories ?? []).slice(0, 3).map((cat) => (
              <Badge key={cat} variant="outline" className="!text-[10px]">{cat}</Badge>
            ))}
          </div>

          <div className="mt-auto flex flex-wrap items-center justify-between gap-2 border-t border-slate-100 pt-3 text-[11px] text-slate-500 dark:border-slate-800">
            <span className="inline-flex items-center gap-1 font-medium text-slate-700 dark:text-slate-300">
              <Database className="h-3.5 w-3.5 text-slate-400" /> {p.asset_count} {p.asset_count === 1 ? 'asset' : 'assets'}
            </span>
            {p.owner_name && (
              <span className="inline-flex max-w-[160px] items-center gap-1 truncate" title={p.owner_name}>
                <User className="h-3 w-3 shrink-0" /> {p.owner_name}
              </span>
            )}
          </div>
          {p.published_on && (
            <div className="text-[10px] text-slate-400">Published {formatDateTime(p.published_on)}</div>
          )}
        </CardContent>
      </Card>
    </Link>
  )
}
