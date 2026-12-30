import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router-dom'
import { Check, ChevronDown, Database, Filter, LayoutGrid, List, Layers, Lock, Search, Shield, TriangleAlert, X } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { CatalogAssetListItem, CatalogListParams } from '@/api/client'
import { useAuth, useHasPermissionAnywhere } from '@/hooks/auth'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { Badge, Button, Input } from '@/components/ui'
import { SelectMenu, TagChip } from '@/components/ui/pickers'
import { certificationBadgeClass, domainBadgeClass, piiBadgeClass, policyKindBadgeClass, runStatusBadgeClass, secureBadgeClass, sourceOriginBadgeClass, tierBadgeClass, typeBadgeClass } from '@/lib/badges'
import { PlatformIcon } from '@/components/platform-icon'
import { ForbiddenPage } from '@/pages/errors'

const ASSET_TYPES = ['model', 'source', 'seed', 'snapshot', 'table', 'view', 'semantic_view']
const RUN_STATUSES = ['success', 'error', 'fail', 'warn', 'skipped', 'pass']
const CERTIFICATIONS = ['verified', 'deprecated', 'none']

function SkeletonCard() {
  return (
    <div className="animate-pulse rounded-xl border border-slate-200 bg-white p-4 shadow-xs dark:border-slate-800 dark:bg-slate-900">
      <div className="h-4 w-1/3 rounded bg-slate-200 dark:bg-slate-800" />
      <div className="mt-2 h-3 w-1/2 rounded bg-slate-100 dark:bg-slate-800" />
      <div className="mt-3 h-3 w-full rounded bg-slate-100 dark:bg-slate-800" />
      <div className="mt-1.5 h-3 w-2/3 rounded bg-slate-100 dark:bg-slate-800" />
      <div className="mt-3 flex gap-2">
        <div className="h-5 w-14 rounded-full bg-slate-100 dark:bg-slate-800" />
        <div className="h-5 w-16 rounded-full bg-slate-100 dark:bg-slate-800" />
      </div>
    </div>
  )
}

function OwnerLabel({ a }: { a: CatalogAssetListItem }) {
  if (!a.owner_name) return <span className="text-slate-400">No owner</span>
  return (
    <span className="inline-flex items-center gap-1" title={a.owner_source === 'domain' ? `Inherited from domain ${a.domain_name || a.domain_slug}` : a.owner_source === 'asset' ? 'Explicit override on asset' : 'No owner'}>
      <span className="flex h-4 w-4 items-center justify-center rounded-full bg-slate-200 text-[9px] font-semibold text-slate-600 dark:bg-slate-700 dark:text-slate-300">
        {initialOf(a.owner_name)}
      </span>
      {a.owner_name}
      {a.owner_source === 'domain' && <span className="text-[10px] text-slate-400">(inherited)</span>}
    </span>
  )
}

function tableHref(a: CatalogAssetListItem, tab = 'schema'): string {
  return `/table/${encodeURIComponent(a.fqn || a.asset_key)}/${tab}`
}

function AssetRow({ a }: { a: CatalogAssetListItem }) {
  const tagsToShow = (a.tags ?? []).slice(0, 3)
  return (
    <Link
      to={tableHref(a)}
      className="grid grid-cols-1 gap-2 rounded-lg px-3 py-2.5 transition-colors hover:bg-slate-50 sm:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_auto] sm:items-center dark:hover:bg-slate-800/40"
    >
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant="palette" className={typeBadgeClass(a.asset_type)}>{a.asset_type}</Badge>
          <span className="truncate text-sm font-semibold text-emerald-700 dark:text-emerald-400">{a.name}</span>
          {a.certification_status && a.certification_status !== 'none' && (
            <Badge variant="palette" className={certificationBadgeClass(a.certification_status)}>{a.certification_status}</Badge>
          )}
          {a.tier && <Badge variant="palette" className={tierBadgeClass(a.tier)}>{a.tier}</Badge>}
          {a.has_pii && <Badge variant="palette" className={piiBadgeClass}>PII</Badge>}
          {a.is_secure && (
            <Badge variant="palette" className={secureBadgeClass}>
              <span className="inline-flex items-center gap-0.5"><Lock className="h-2.5 w-2.5" /> Secure</span>
            </Badge>
          )}
          {(a.policy_count ?? 0) > 0 && (
            <Badge variant="palette" className={policyKindBadgeClass('MASKING_POLICY')}>
              <span className="inline-flex items-center gap-0.5"><Shield className="h-2.5 w-2.5" /> Policy ({a.policy_count})</span>
            </Badge>
          )}
        </div>
        <div className="mt-1 flex flex-wrap items-center gap-1.5">
          <span className="truncate font-mono text-[11px] text-slate-500">{a.asset_key}</span>
          {a.domain_slug && <Badge variant="palette" className={`${domainBadgeClass(a.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>{a.domain_name || a.domain_slug}</Badge>}
          {a.source_origin.map((o) => (
            <Badge key={o} variant="palette" className={`${sourceOriginBadgeClass(o)} !px-1.5 !py-0 !text-[10px]`}>
              <span className="inline-flex items-center gap-1"><PlatformIcon platform={o} className="h-2.5 w-2.5" />{o}</span>
            </Badge>
          ))}
        </div>
      </div>
      <div className="line-clamp-1 text-xs text-slate-600 dark:text-slate-400">
        {a.description ? a.description : <span className="italic text-slate-400">No description yet</span>}
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-slate-500 sm:justify-end">
        <span className="inline-flex items-center gap-1"><Layers className="h-3 w-3" /> {a.column_count}</span>
        <OwnerLabel a={a} />
        {a.latest_run_status && <Badge variant="palette" className={`${runStatusBadgeClass(a.latest_run_status)} !px-1.5 !py-0 !text-[10px]`}>{a.latest_run_status}</Badge>}
        {tagsToShow.map((t) => (
          <span key={t} className="rounded-full bg-slate-100 px-1.5 py-0.5 dark:bg-slate-800">#{t}</span>
        ))}
      </div>
    </Link>
  )
}

function initialOf(name?: string | null) {
  if (!name) return '?'
  return name.trim().charAt(0).toUpperCase() || '?'
}

function AssetCard({ a }: { a: CatalogAssetListItem }) {
  const tagsToShow = (a.tags ?? []).slice(0, 3)
  return (
    <Link
      to={tableHref(a)}
      className="group block rounded-xl border border-slate-200 bg-white p-4 shadow-xs transition-colors hover:border-emerald-400 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-emerald-700"
    >
      {/* Row 1 */}
      <div className="flex flex-wrap items-center gap-1.5">
        <Badge variant="palette" className={typeBadgeClass(a.asset_type)}>{a.asset_type}</Badge>
        <span className="text-sm font-semibold text-emerald-700 group-hover:underline dark:text-emerald-400">{a.name}</span>
        {a.certification_status && a.certification_status !== 'none' && (
          <Badge variant="palette" className={certificationBadgeClass(a.certification_status)}>{a.certification_status}</Badge>
        )}
        {a.tier && <Badge variant="palette" className={tierBadgeClass(a.tier)}>{a.tier}</Badge>}
        {a.has_pii && <Badge variant="palette" className={piiBadgeClass}>PII</Badge>}
        {a.is_secure && (
          <Badge variant="palette" className={secureBadgeClass}>
            <span className="inline-flex items-center gap-0.5"><Lock className="h-2.5 w-2.5" /> Secure</span>
          </Badge>
        )}
        {(a.policy_count ?? 0) > 0 && (
          <Badge variant="palette" className={policyKindBadgeClass('MASKING_POLICY')}>
            <span className="inline-flex items-center gap-0.5"><Shield className="h-2.5 w-2.5" /> Policy ({a.policy_count})</span>
          </Badge>
        )}
      </div>
      {/* Row 2 */}
      <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
        <span className="truncate font-mono text-[11px] text-slate-500">{a.asset_key}</span>
        {a.domain_slug && <Badge variant="palette" className={`${domainBadgeClass(a.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>{a.domain_name || a.domain_slug}</Badge>}
        {a.source_origin.map((o) => (
          <Badge key={o} variant="palette" className={`${sourceOriginBadgeClass(o)} !px-1.5 !py-0 !text-[10px]`}>
            <span className="inline-flex items-center gap-1"><PlatformIcon platform={o} className="h-2.5 w-2.5" />{o}</span>
          </Badge>
        ))}
      </div>
      {/* Row 3 */}
      <p className="mt-2 line-clamp-2 text-xs text-slate-600 dark:text-slate-400">
        {a.description ? a.description : <span className="italic text-slate-400">No description yet</span>}
      </p>
      {/* Row 4 */}
      <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[11px] text-slate-500">
        <span className="inline-flex items-center gap-1">
          <Layers className="h-3 w-3" /> {a.column_count} columns
        </span>
        <OwnerLabel a={a} />
        {a.latest_run_status && <Badge variant="palette" className={`${runStatusBadgeClass(a.latest_run_status)} !px-1.5 !py-0 !text-[10px]`}>{a.latest_run_status}</Badge>}
        {tagsToShow.map((t) => (
          <span key={t} className="rounded-full bg-slate-100 px-1.5 py-0.5 dark:bg-slate-800">#{t}</span>
        ))}
      </div>
    </Link>
  )
}

export default function DiscoverPage() {
  const { me } = useAuth()
  const canRead = useHasPermissionAnywhere('metadata:read')
  const readDomains = me?.domain_permissions.filter((d) => d.permissions.includes('metadata:read')) ?? []
  const tagGroups = useQuery({ queryKey: ['tag-groups'], queryFn: api.tagGroups, enabled: canRead, staleTime: 5 * 60_000, retry: false })
  const [params, setParams] = useSearchParams()
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [view, setView] = useState<'grid' | 'list'>(() => {
    if (typeof window === 'undefined') return 'grid'
    return localStorage.getItem('lensadata-discover-view') === 'list' ? 'list' : 'grid'
  })
  const setViewMode = (next: 'grid' | 'list') => {
    setView(next)
    localStorage.setItem('lensadata-discover-view', next)
  }

  const q = params.get('q') ?? ''
  const domain = params.get('domain') ?? ''
  const assetType = params.get('asset_type') ?? ''
  const runStatus = params.get('run_status') ?? ''
  const tag = params.get('tag') ?? ''
  const certification = params.get('certification') ?? ''
  const pii = params.get('pii') === 'true'
  const hasPolicy = params.get('has_policy') === 'true'
  const policyKind = params.get('policy_kind') ?? ''
  const isSecure = params.get('is_secure') === 'true'
  const service = params.get('service') ?? ''
  const database = params.get('database') ?? ''
  const schemaName = params.get('schema') ?? ''
  const dataProduct = params.get('data_product') ?? ''
  const sortParam = params.get('sort') ?? ''
  const offset = Number(params.get('offset') ?? '0')
  const pageSize = 25

  const [qInput, setQInput] = useState(q)
  const debouncedQInput = useDebouncedValue(qInput, 300)
  const [serviceInput, setServiceInput] = useState(service)
  const [databaseInput, setDatabaseInput] = useState(database)
  const [schemaInput, setSchemaInput] = useState(schemaName)
  const [dataProductInput, setDataProductInput] = useState(dataProduct)
  // Sync input when URL ?q changes externally (command palette / back button).
  useEffect(() => {
    setQInput(q)
  }, [q])
  useEffect(() => { setServiceInput(service) }, [service])
  useEffect(() => { setDatabaseInput(database) }, [database])
  useEffect(() => { setSchemaInput(schemaName) }, [schemaName])
  useEffect(() => { setDataProductInput(dataProduct) }, [dataProduct])
  useEffect(() => {
    if (debouncedQInput !== q) {
      const next = new URLSearchParams(params)
      if (debouncedQInput.trim()) next.set('q', debouncedQInput.trim())
      else next.delete('q')
      next.delete('offset')
      setParams(next, { replace: true })
    }
  }, [debouncedQInput, q, params, setParams])

  const setFilter = (key: string, value: string) => {
    const next = new URLSearchParams(params)
    if (value) next.set(key, value)
    else next.delete(key)
    next.delete('offset')
    setParams(next, { replace: true })
  }

  const setOffset = (value: number) => {
    const next = new URLSearchParams(params)
    if (value > 0) next.set('offset', String(value))
    else next.delete('offset')
    setParams(next, { replace: true })
  }

  const clearAll = () => {
    const next = new URLSearchParams()
    if (q) next.set('q', q)
    setParams(next, { replace: true })
  }

  const securityFilterValue = isSecure
    ? 'is_secure'
    : policyKind
      ? `kind:${policyKind}`
      : hasPolicy
        ? 'has_policy'
        : ''

  const setSecurityFilter = (val: string) => {
    const next = new URLSearchParams(params)
    next.delete('has_policy')
    next.delete('policy_kind')
    next.delete('is_secure')
    if (val === 'has_policy') next.set('has_policy', 'true')
    else if (val === 'is_secure') next.set('is_secure', 'true')
    else if (val.startsWith('kind:')) next.set('policy_kind', val.slice(5))
    next.delete('offset')
    setParams(next, { replace: true })
  }

  const effectiveSort = sortParam || (q ? 'relevance' : 'asset_key')
  const listParams: CatalogListParams = {
    q: q || undefined,
    domain: domain || undefined,
    asset_type: assetType || undefined,
    run_status: runStatus || undefined,
    tag: tag || undefined,
    certification: certification || undefined,
    pii: pii || undefined,
    has_policy: hasPolicy || undefined,
    policy_kind: policyKind || undefined,
    is_secure: isSecure || undefined,
    service: service || undefined,
    database: database || undefined,
    schema: schemaName || undefined,
    data_product: dataProduct || undefined,
    sort: sortParam || undefined,
    limit: pageSize,
    offset,
  }

  const list = useQuery({
    queryKey: ['catalog-assets', listParams],
    queryFn: () => api.catalogAssets(listParams),
    enabled: canRead,
    retry: false,
  })

  if (!canRead && readDomains.length === 0) return <ForbiddenPage />

  const assets: CatalogAssetListItem[] = list.data?.assets ?? []
  const total = list.data?.total ?? 0
  const hasPrev = offset > 0
  const hasNext = offset + pageSize < total
  const activeFilters: { key: string; value: string; label: string }[] = []
  if (domain) activeFilters.push({ key: 'domain', value: domain, label: `Domain: ${domain}` })
  if (assetType) activeFilters.push({ key: 'asset_type', value: assetType, label: `Type: ${assetType}` })
  if (certification) activeFilters.push({ key: 'certification', value: certification, label: `Certification: ${certification}` })
  if (runStatus) activeFilters.push({ key: 'run_status', value: runStatus, label: `Run: ${runStatus}` })
  if (pii) activeFilters.push({ key: 'pii', value: 'true', label: 'PII only' })
  if (hasPolicy) activeFilters.push({ key: 'has_policy', value: 'true', label: 'Has Policy' })
  if (policyKind) activeFilters.push({ key: 'policy_kind', value: policyKind, label: `Policy: ${policyKind}` })
  if (isSecure) activeFilters.push({ key: 'is_secure', value: 'true', label: 'Secure Only' })
  if (service) activeFilters.push({ key: 'service', value: service, label: `Service: ${service}` })
  if (database) activeFilters.push({ key: 'database', value: database, label: `Database: ${database}` })
  if (schemaName) activeFilters.push({ key: 'schema', value: schemaName, label: `Schema: ${schemaName}` })
  if (dataProduct) activeFilters.push({ key: 'data_product', value: dataProduct, label: `Data product: ${dataProduct}` })
  if (tag) activeFilters.push({ key: 'tag', value: tag, label: `Tag: ${tag}` })


  const facetSidebar = (
    <aside className="space-y-4">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-1.5 text-sm font-semibold"><Filter className="h-4 w-4" /> Filters</div>
        {activeFilters.length > 0 && (
          <button type="button" onClick={clearAll} className="text-xs text-emerald-700 hover:underline dark:text-emerald-400">Clear all</button>
        )}
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Domain</label>
        <SelectMenu
          value={domain}
          onValueChange={(v) => setFilter('domain', v)}
          ariaLabel="Filter domain"
          size="md"
          className="text-xs"
          options={[
            { value: '', label: 'All domains' },
            ...readDomains.map((d) => ({ value: d.domain_slug, label: d.domain_name || d.domain_slug })),
          ]}
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Service</label>
        <Input
          value={serviceInput}
          onChange={(e) => setServiceInput(e.target.value)}
          onBlur={() => setFilter('service', serviceInput.trim())}
          onKeyDown={(e) => { if (e.key === 'Enter') setFilter('service', serviceInput.trim()) }}
          placeholder="e.g. amman_snowflake"
          className="h-10 text-sm"
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Database</label>
        <Input
          value={databaseInput}
          onChange={(e) => setDatabaseInput(e.target.value)}
          onBlur={() => setFilter('database', databaseInput.trim())}
          onKeyDown={(e) => { if (e.key === 'Enter') setFilter('database', databaseInput.trim()) }}
          placeholder="e.g. DEV_ENT_AMMAN_DATA"
          className="h-10 text-sm"
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Schema</label>
        <Input
          value={schemaInput}
          onChange={(e) => setSchemaInput(e.target.value)}
          onBlur={() => setFilter('schema', schemaInput.trim())}
          onKeyDown={(e) => { if (e.key === 'Enter') setFilter('schema', schemaInput.trim()) }}
          placeholder="e.g. SCH_SILVER"
          className="h-10 text-sm"
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Data Product</label>
        <Input
          value={dataProductInput}
          onChange={(e) => setDataProductInput(e.target.value)}
          onBlur={() => setFilter('data_product', dataProductInput.trim())}
          onKeyDown={(e) => { if (e.key === 'Enter') setFilter('data_product', dataProductInput.trim()) }}
          placeholder="e.g. DP01-F01"
          className="h-10 text-sm"
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Asset Type</label>
        <SelectMenu
          value={assetType}
          onValueChange={(v) => setFilter('asset_type', v)}
          ariaLabel="Filter asset type"
          size="md"
          className="text-xs"
          options={[{ value: '', label: 'All types' }, ...ASSET_TYPES.map((t) => ({ value: t, label: t }))]}
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Certification</label>
        <SelectMenu
          value={certification}
          onValueChange={(v) => setFilter('certification', v)}
          ariaLabel="Filter certification"
          size="md"
          className="text-xs"
          options={[{ value: '', label: 'Any certification' }, ...CERTIFICATIONS.map((c) => ({ value: c, label: c }))]}
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Run Status</label>
        <SelectMenu
          value={runStatus}
          onValueChange={(v) => setFilter('run_status', v)}
          ariaLabel="Filter run status"
          size="md"
          className="text-xs"
          options={[{ value: '', label: 'Any status' }, ...RUN_STATUSES.map((s) => ({ value: s, label: s }))]}
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Security / Policy</label>
        <SelectMenu
          value={securityFilterValue}
          onValueChange={setSecurityFilter}
          ariaLabel="Filter security policy"
          size="md"
          className="text-xs"
          options={[
            { value: '', label: 'Any' },
            { value: 'has_policy', label: 'Has Policy' },
            { value: 'kind:MASKING_POLICY', label: 'Masking Policy' },
            { value: 'kind:ROW_ACCESS_POLICY', label: 'Row Access Policy' },
            { value: 'kind:AGGREGATION_POLICY', label: 'Aggregation Policy' },
            { value: 'is_secure', label: 'Secure Only' },
          ]}
        />
      </div>
      <div>
        <label className="mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400">Tags</label>
        <TagFilterPicker groups={(tagGroups.data?.groups ?? []) as unknown as TagFilterGroup[]} value={tag} onChange={(v) => setFilter('tag', v)} />
      </div>
      <label className="flex cursor-pointer items-center gap-2 rounded-md border border-slate-200 p-2 text-xs dark:border-slate-700">
        <input type="checkbox" checked={pii} onChange={(e) => setFilter('pii', e.target.checked ? 'true' : '')} />
        PII only
      </label>
    </aside>
  )

  return (
    <div className="space-y-5">
      <div>
        <h1 className="text-2xl font-bold tracking-tight">Explore</h1>
        <p className="text-sm text-slate-600 dark:text-slate-300">Search and explore metadata assets across services, databases, schemas, domains, tags, and data products.</p>
      </div>

      <div className="flex flex-col gap-5 lg:flex-row">
        {/* Facet sidebar */}
        <div className="lg:w-60 lg:shrink-0">
          <button
            type="button"
            onClick={() => setFiltersOpen((o) => !o)}
            className="mb-3 flex w-full items-center justify-between rounded-md border border-slate-200 px-3 py-2 text-sm font-medium lg:hidden dark:border-slate-700"
          >
            <span className="inline-flex items-center gap-1.5"><Filter className="h-4 w-4" /> Filters {activeFilters.length > 0 ? `(${activeFilters.length})` : ''}</span>
            <span className="text-xs text-slate-500">{filtersOpen ? 'Hide' : 'Show'}</span>
          </button>
          <div className={`${filtersOpen ? 'block' : 'hidden'} rounded-xl border border-slate-200 bg-white p-4 lg:sticky lg:top-4 lg:block dark:border-slate-800 dark:bg-slate-900`}>
            {facetSidebar}
          </div>
        </div>

        {/* Main results */}
        <div className="min-w-0 flex-1 space-y-4">
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <div className="relative min-w-[260px] flex-1">
              <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
              <Input
                value={qInput}
                onChange={(e) => setQInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    const next = new URLSearchParams(params)
                    if (qInput.trim()) next.set('q', qInput.trim())
                    else next.delete('q')
                    next.delete('offset')
                    setParams(next, { replace: true })
                  }
                }}
                placeholder="Search name, key, description, column, tag…"
                className="h-10 pl-9"
                aria-label="Search assets"
              />
            </div>
            <SelectMenu
              value={effectiveSort}
              onValueChange={(v) => setFilter('sort', v === (q ? 'relevance' : 'asset_key') ? '' : v)}
              ariaLabel="Sort results"
              size="md"
              className="w-[190px]"
              options={[
                { value: 'relevance', label: 'Relevance / Key' },
                { value: 'name', label: 'Name' },
                { value: 'updated_at', label: 'Recently Updated' },
              ]}
            />
          </div>

          {activeFilters.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              {activeFilters.map((f) => (
                <span key={f.key} className="inline-flex items-center gap-1 rounded-full border border-slate-200 bg-white px-2 py-0.5 text-[11px] dark:border-slate-700 dark:bg-slate-900">
                  {f.label}
                  <button type="button" onClick={() => setFilter(f.key, '')} aria-label={`Remove ${f.label}`} className="text-slate-400 hover:text-red-600">
                    <X className="h-3 w-3" />
                  </button>
                </span>
              ))}
            </div>
          )}

          <div className="flex items-center justify-between gap-2 text-xs text-slate-500">
            <span>{list.isLoading ? 'Searching…' : `${total} result${total === 1 ? '' : 's'}`}{q ? ` for “${q}”` : ''}</span>
            <div className="flex items-center gap-2">
              {list.data && (list.data as unknown as { search_mode?: string }).search_mode === 'ilike_fallback' && <span>fallback search</span>}
              <div className="inline-flex rounded-md border border-slate-200 bg-white p-0.5 dark:border-slate-700 dark:bg-slate-900" role="group" aria-label="Result view">
                <button
                  type="button"
                  onClick={() => setViewMode('grid')}
                  aria-label="Grid view"
                  aria-pressed={view === 'grid'}
                  className={`inline-flex h-7 w-8 items-center justify-center rounded ${view === 'grid' ? 'bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100' : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'}`}
                >
                  <LayoutGrid className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  onClick={() => setViewMode('list')}
                  aria-label="List view"
                  aria-pressed={view === 'list'}
                  className={`inline-flex h-7 w-8 items-center justify-center rounded ${view === 'list' ? 'bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100' : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'}`}
                >
                  <List className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          </div>

          {list.isError && (
            <div className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300">
              <TriangleAlert className="h-4 w-4" />
              {list.error instanceof ApiError && list.error.status === 403 ? '403 Forbidden — no metadata:read access.' : (list.error as Error).message}
            </div>
          )}

          {list.isLoading && (
            <div className="grid gap-3 md:grid-cols-2">
              {[0, 1, 2, 3, 4, 5].map((i) => <SkeletonCard key={i} />)}
            </div>
          )}

          {!list.isLoading && assets.length === 0 && (
            <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-300 bg-white p-10 text-center dark:border-slate-700 dark:bg-slate-900">
              <Database className="h-10 w-10 text-slate-300 dark:text-slate-600" />
              <h3 className="mt-3 text-sm font-semibold">No assets found</h3>
              <p className="mt-1 text-xs text-slate-500">
                {activeFilters.length > 0 || q ? 'Try adjusting your search or clearing filters.' : 'No assets have been ingested yet.'}
              </p>
              {(activeFilters.length > 0 || q) && (
                <Button variant="outline" size="sm" className="mt-3" onClick={() => { clearAll(); setQInput('') }}>
                  Reset filters
                </Button>
              )}
            </div>
          )}

          {!list.isLoading && assets.length > 0 && (
            view === 'grid' ? (
              <div className="grid gap-3 md:grid-cols-2">
                {assets.map((a) => <AssetCard key={a.id} a={a} />)}
              </div>
            ) : (
              <div className="divide-y divide-slate-100 rounded-xl border border-slate-200 bg-white py-1 shadow-xs dark:divide-slate-800 dark:border-slate-800 dark:bg-slate-900">
                {assets.map((a) => <AssetRow key={a.id} a={a} />)}
              </div>
            )
          )}

          {total > pageSize && (
            <div className="flex items-center justify-between text-sm text-slate-500">
              <span>Showing {assets.length === 0 ? 0 : offset + 1}–{offset + assets.length} of {total}</span>
              <div className="flex gap-2">
                <button
                  disabled={!hasPrev}
                  onClick={() => setOffset(Math.max(0, offset - pageSize))}
                  className="rounded-md border px-3 py-1 disabled:opacity-40 dark:border-slate-700"
                >
                  Previous
                </button>
                <button
                  disabled={!hasNext}
                  onClick={() => setOffset(offset + pageSize)}
                  className="rounded-md border px-3 py-1 disabled:opacity-40 dark:border-slate-700"
                >
                  Next
                </button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

/** Single-select grouped tag filter popover (Tags filter in Explore). */
interface TagFilterGroup {
  id: string
  slug: string
  name: string
  mutually_exclusive: boolean
  tags: Array<{ id: string; fqn: string; slug: string; name: string; color_key: string }>
}

function TagFilterPicker({
  groups,
  value,
  onChange,
}: {
  groups: TagFilterGroup[]
  value: string
  onChange: (v: string) => void
}) {
  const selected = groups.flatMap((g) => g.tags.map((t) => ({ ...t, group_name: g.name, group_slug: g.slug }))).find((t) => t.fqn === value)
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const filtered = groups
    .map((g) => ({
      ...g,
      tags: g.tags.filter((t) => !query.trim() || t.name.toLowerCase().includes(query.trim().toLowerCase()) || t.fqn.toLowerCase().includes(query.trim().toLowerCase())),
    }))
    .filter((g) => g.tags.length > 0)
  return (
    <div className="relative">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-label="Filter tag"
        className="flex h-10 w-full items-center justify-between gap-2 rounded-lg border border-slate-200 bg-white px-3 text-left text-xs font-medium text-slate-700 hover:border-slate-300 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
      >
        {selected ? (
          <TagChip tag={{ name: selected.name, fqn: selected.fqn, group_name: selected.group_name, group_slug: selected.group_slug, color_key: selected.color_key }} />
        ) : (
          <span className="text-slate-400">Any tag</span>
        )}
        <span className="flex items-center gap-1">
          {value && (
            <span
              role="button"
              tabIndex={0}
              aria-label="Clear tag filter"
              onClick={(e) => { e.stopPropagation(); onChange('') }}
              onKeyDown={(e) => { if (e.key === 'Enter') { e.stopPropagation(); onChange('') } }}
              className="rounded p-0.5 text-slate-400 hover:text-slate-700"
            >
              <X className="h-3 w-3" />
            </span>
          )}
          <ChevronDown className="h-4 w-4 text-slate-400" />
        </span>
      </button>
      {open && (
        <>
          <div className="fixed inset-0 z-30" onClick={() => setOpen(false)} />
          <div className="absolute left-0 top-11 z-40 w-[260px] overflow-hidden rounded-lg border border-slate-200 bg-white shadow-lg dark:border-slate-700 dark:bg-slate-900">
            <div className="border-b border-slate-100 p-2 dark:border-slate-800">
              <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search tags…" className="h-8 text-xs" aria-label="Search tags filter" />
            </div>
            <div className="max-h-64 overflow-y-auto p-1">
              {filtered.length === 0 && <div className="px-2 py-2 text-xs text-slate-500">No results</div>}
              {filtered.map((g) => (
                <div key={g.id} className="mb-1">
                  <div className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wide text-slate-400">{g.name}</div>
                  {g.tags.map((t) => (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => { onChange(t.fqn === value ? '' : t.fqn); setOpen(false); setQuery('') }}
                      className="flex w-full items-center justify-between rounded-md px-2 py-1.5 text-left text-[12px] hover:bg-slate-50 dark:hover:bg-slate-800"
                    >
                      <TagChip tag={{ name: t.name, fqn: t.fqn, group_name: g.name, group_slug: g.slug, color_key: t.color_key }} />
                      {t.fqn === value && <Check className="h-3.5 w-3.5 text-emerald-600" />}
                    </button>
                  ))}
                </div>
              ))}
            </div>
          </div>
        </>
      )}
    </div>
  )
}
