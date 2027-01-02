import { useEffect, useMemo, useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import {
  BookOpen,
  Columns3,
  Database,
  Globe,
  KeyRound,
  LayoutGrid,
  Layers,
  List,
  Lock,
  Search,
  Shield,
  Sparkles,
  Tag as TagIcon,
  TriangleAlert,
  X,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type {
  CatalogAssetListItem,
  CatalogColumnSearchItem,
  CatalogListParams,
  GlossaryTerm,
} from '@/api/client'
import { useAuth, useHasPermissionAnywhere } from '@/hooks/auth'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { Badge, Button, Input } from '@/components/ui'
import { SelectMenu, TagChip } from '@/components/ui/pickers'
import {
  certificationBadgeClass,
  domainBadgeClass,
  glossaryStatusBadgeClass,
  piiBadgeClass,
  policyKindBadgeClass,
  runStatusBadgeClass,
  secureBadgeClass,
  sourceOriginBadgeClass,
  tagColorBadgeClass,
  tierBadgeClass,
  typeBadgeClass,
} from '@/lib/badges'
import { platformLabel } from '@/lib/platforms'
import { PlatformIcon } from '@/components/platform-icon'
import { ForbiddenPage } from '@/pages/errors'
import {
  assetTypeLabel,
  certificationDisplayLabel,
  entityModeLabel,
  parseCsvParam,
  parseEntityMode,
  policyKindLabel,
  tierDisplayLabel,
  toggleCsvList,
  toggleGroupTypes,
  type ExploreEntityMode,
  type ExploreFilterState,
} from '@/components/explore/explore-helpers'
import { ExplorePlatformRail } from '@/components/explore/platform-rail'
import { ExploreTopFilterBar } from '@/components/explore/top-filter-bar'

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

function initialOf(name?: string | null) {
  if (!name) return '?'
  return name.trim().charAt(0).toUpperCase() || '?'
}

function OwnerLabel({ a }: { a: CatalogAssetListItem }) {
  if (!a.owner_name) return <span className="text-slate-400">No owner</span>
  return (
    <span
      className="inline-flex items-center gap-1"
      title={
        a.owner_source === 'domain'
          ? `Inherited from domain ${a.domain_name || a.domain_slug}`
          : a.owner_source === 'asset'
            ? 'Explicit override on asset'
            : 'No owner'
      }
    >
      <span className="flex h-4 w-4 items-center justify-center rounded-full bg-slate-200 text-[9px] font-semibold text-slate-600 dark:bg-slate-700 dark:text-slate-300">
        {initialOf(a.owner_name)}
      </span>
      {a.owner_name}
      {a.owner_source === 'domain' && <span className="text-[10px] text-slate-400">(inherited)</span>}
    </span>
  )
}

function tableHref(a: { fqn?: string; asset_key: string }, tab = 'schema'): string {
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
          <Badge variant="palette" className={typeBadgeClass(a.asset_type)}>
            {assetTypeLabel(a.asset_type)}
          </Badge>
          <span className="truncate text-sm font-semibold text-emerald-700 dark:text-emerald-400">{a.name}</span>
          {a.certification_status && a.certification_status !== 'none' && (
            <Badge variant="palette" className={certificationBadgeClass(a.certification_status)}>
              {a.certification_status}
            </Badge>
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
          {a.domain_slug && (
            <Badge variant="palette" className={`${domainBadgeClass(a.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>
              {a.domain_name || a.domain_slug}
            </Badge>
          )}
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
        {a.latest_run_status && (
          <Badge variant="palette" className={`${runStatusBadgeClass(a.latest_run_status)} !px-1.5 !py-0 !text-[10px]`}>
            {a.latest_run_status}
          </Badge>
        )}
        {tagsToShow.map((t) => (
          <span key={t} className="rounded-full bg-slate-100 px-1.5 py-0.5 dark:bg-slate-800">#{t}</span>
        ))}
      </div>
    </Link>
  )
}

function AssetCard({ a }: { a: CatalogAssetListItem }) {
  const tagsToShow = (a.tags ?? []).slice(0, 3)
  return (
    <Link
      to={tableHref(a)}
      className="group block rounded-xl border border-slate-200 bg-white p-4 shadow-xs transition-colors hover:border-emerald-400 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-emerald-700"
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <Badge variant="palette" className={typeBadgeClass(a.asset_type)}>
          {assetTypeLabel(a.asset_type)}
        </Badge>
        <span className="text-sm font-semibold text-emerald-700 group-hover:underline dark:text-emerald-400">{a.name}</span>
        {a.certification_status && a.certification_status !== 'none' && (
          <Badge variant="palette" className={certificationBadgeClass(a.certification_status)}>
            {a.certification_status}
          </Badge>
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
      <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
        <span className="truncate font-mono text-[11px] text-slate-500">{a.asset_key}</span>
        {a.domain_slug && (
          <Badge variant="palette" className={`${domainBadgeClass(a.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>
            {a.domain_name || a.domain_slug}
          </Badge>
        )}
        {a.source_origin.map((o) => (
          <Badge key={o} variant="palette" className={`${sourceOriginBadgeClass(o)} !px-1.5 !py-0 !text-[10px]`}>
            <span className="inline-flex items-center gap-1"><PlatformIcon platform={o} className="h-2.5 w-2.5" />{o}</span>
          </Badge>
        ))}
      </div>
      <p className="mt-2 line-clamp-2 text-xs text-slate-600 dark:text-slate-400">
        {a.description ? a.description : <span className="italic text-slate-400">No description yet</span>}
      </p>
      <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[11px] text-slate-500">
        <span className="inline-flex items-center gap-1">
          <Layers className="h-3 w-3" /> {a.column_count} {a.platform === 'powerbi' ? 'fields' : 'columns'}
        </span>
        <OwnerLabel a={a} />
        {a.latest_run_status && (
          <Badge variant="palette" className={`${runStatusBadgeClass(a.latest_run_status)} !px-1.5 !py-0 !text-[10px]`}>
            {a.latest_run_status}
          </Badge>
        )}
        {tagsToShow.map((t) => (
          <span key={t} className="rounded-full bg-slate-100 px-1.5 py-0.5 dark:bg-slate-800">#{t}</span>
        ))}
      </div>
    </Link>
  )
}

function ColumnResultRow({ c }: { c: CatalogColumnSearchItem }) {
  return (
    <Link
      to={tableHref({ asset_key: c.asset_key }, 'schema')}
      className="flex flex-col gap-1.5 px-4 py-3 transition-colors hover:bg-slate-50 sm:flex-row sm:items-center sm:justify-between dark:hover:bg-slate-800/40"
    >
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-1.5">
          <Columns3 className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
          <span className="font-mono text-sm font-semibold text-emerald-700 dark:text-emerald-400">{c.column_name}</span>
          {c.data_type && (
            <Badge variant="secondary" className="font-mono text-[10px]">
              {c.data_type}
            </Badge>
          )}
          {c.is_primary_key && (
            <Badge variant="palette" className="border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
              <span className="inline-flex items-center gap-0.5"><KeyRound className="h-2.5 w-2.5" /> PK</span>
            </Badge>
          )}
          {c.is_foreign_key && (
            <Badge variant="palette" className="border-sky-200 bg-sky-50 text-sky-800 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300">
              FK
            </Badge>
          )}
          {c.is_masked && (
            <Badge variant="palette" className={policyKindBadgeClass('MASKING_POLICY')}>
              <span className="inline-flex items-center gap-0.5"><Shield className="h-2.5 w-2.5" /> Masked</span>
            </Badge>
          )}
        </div>
        <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-slate-500">
          <span className="inline-flex items-center gap-1 font-medium text-slate-700 dark:text-slate-300">
            <PlatformIcon platform={c.platform} className="h-3 w-3" />
            {c.asset_name}
          </span>
          <span className="truncate font-mono text-slate-400">{c.asset_key}</span>
          {c.domain_slug && (
            <Badge variant="palette" className={`${domainBadgeClass(c.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>
              {c.domain_name || c.domain_slug}
            </Badge>
          )}
        </div>
        {c.column_description && (
          <p className="mt-1 line-clamp-1 text-xs text-slate-600 dark:text-slate-400">{c.column_description}</p>
        )}
      </div>
      <div className="flex shrink-0 items-center gap-2 text-[11px] text-slate-500">
        {c.certification_status && c.certification_status !== 'none' && (
          <Badge variant="palette" className={certificationBadgeClass(c.certification_status)}>
            {c.certification_status}
          </Badge>
        )}
        {c.owner_name && <span>{c.owner_name}</span>}
      </div>
    </Link>
  )
}

function GlossaryResultCard({ t }: { t: GlossaryTerm }) {
  return (
    <Link
      to={`/glossary/${t.id}`}
      className="group block rounded-xl border border-slate-200 bg-white p-4 shadow-xs transition-colors hover:border-emerald-400 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-emerald-700"
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <BookOpen className="h-3.5 w-3.5 text-violet-600 dark:text-violet-400" />
        <span className="text-sm font-semibold text-emerald-700 group-hover:underline dark:text-emerald-400">{t.name}</span>
        {t.group_name && (
          <Badge variant="palette" className={tagColorBadgeClass(t.group_color_key ?? 'blue')}>
            {t.group_name}
          </Badge>
        )}
        <Badge variant="palette" className={glossaryStatusBadgeClass(t.status)}>{t.status}</Badge>
      </div>
      <p className="mt-2 line-clamp-2 text-xs text-slate-600 dark:text-slate-400">{t.definition}</p>
      <div className="mt-3 flex flex-wrap items-center gap-2 text-[11px] text-slate-500">
        <Badge variant="palette" className={`${domainBadgeClass(t.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>
          {t.domain_name || t.domain_slug}
        </Badge>
        <span>{t.usage_count ?? 0} linked assets</span>
        {t.owner_name && <span>Owner: {t.owner_name}</span>}
      </div>
    </Link>
  )
}

export default function DiscoverPage() {
  const { me } = useAuth()
  const navigate = useNavigate()
  const canRead = useHasPermissionAnywhere('metadata:read')
  const readDomains = useMemo(
    () => me?.domain_permissions.filter((d) => d.permissions.includes('metadata:read')) ?? [],
    [me],
  )
  const [params, setParams] = useSearchParams()
  const [view, setView] = useState<'grid' | 'list'>(() => {
    if (typeof window === 'undefined') return 'grid'
    return localStorage.getItem('lensadata-discover-view') === 'list' ? 'list' : 'grid'
  })
  const setViewMode = (next: 'grid' | 'list') => {
    setView(next)
    localStorage.setItem('lensadata-discover-view', next)
  }

  const q = params.get('q') ?? ''
  const filterState: ExploreFilterState = useMemo(
    () => ({
      entity: parseEntityMode(params.get('entity')),
      platforms: parseCsvParam(params.get('platform')),
      assetTypes: parseCsvParam(params.get('asset_type')),
      domains: parseCsvParam(params.get('domain')),
      services: parseCsvParam(params.get('service')),
      databases: parseCsvParam(params.get('database')),
      schemas: parseCsvParam(params.get('schema')),
      owners: parseCsvParam(params.get('owner')),
      tiers: parseCsvParam(params.get('tier')),
      certifications: parseCsvParam(params.get('certification')),
      tags: parseCsvParam(params.get('tag')),
      glossaryTerms: parseCsvParam(params.get('glossary_term')),
      dataProducts: parseCsvParam(params.get('data_product')),
      runStatuses: parseCsvParam(params.get('run_status')),
      policyKinds: parseCsvParam(params.get('policy_kind')),
      pii: params.get('pii') === 'true',
      hasPolicy: params.get('has_policy') === 'true',
      isSecure: params.get('is_secure') === 'true',
    }),
    [params],
  )
  const sortParam = params.get('sort') ?? ''
  const rawSearchMode = params.get('search_mode')
  const searchMode: 'hybrid' | 'lexical' = rawSearchMode === 'lexical' ? 'lexical' : 'hybrid'
  const offset = Number(params.get('offset') ?? '0')
  const pageSize = 25

  const [qInput, setQInput] = useState(q)
  const debouncedQInput = useDebouncedValue(qInput, 300)
  useEffect(() => {
    setQInput(q)
  }, [q])
  useEffect(() => {
    const trimmed = debouncedQInput.trim()
    if (qInput === debouncedQInput && trimmed !== q) {
      const next = new URLSearchParams(params)
      if (trimmed) next.set('q', trimmed)
      else next.delete('q')
      next.delete('offset')
      setParams(next, { replace: true })
    }
  }, [debouncedQInput, qInput, q, params, setParams])

  const setKey = (key: string, value: string) => {
    const next = new URLSearchParams(params)
    if (value) next.set(key, value)
    else next.delete(key)
    next.delete('offset')
    setParams(next, { replace: true })
  }

  const selectEntity = (entity: ExploreEntityMode) => {
    const next = new URLSearchParams(params)
    if (entity === 'assets') {
      next.delete('entity')
    } else {
      next.set('entity', entity)
      next.delete('asset_type')
    }
    next.delete('offset')
    setParams(next, { replace: true })
  }

  const setAssetTypes = (types: string[]) => {
    const next = new URLSearchParams(params)
    next.delete('entity')
    if (types.length > 0) next.set('asset_type', types.join(','))
    else next.delete('asset_type')
    next.delete('offset')
    setParams(next, { replace: true })
  }

  const toggleMulti = (key: string, value: string) => {
    const current = parseCsvParam(params.get(key))
    const updated = toggleCsvList(current, value)
    setKey(key, updated.join(','))
  }

  const removeMultiValue = (key: string, value: string) => {
    const current = parseCsvParam(params.get(key))
    const updated = current.filter((x) => x.toLowerCase() !== value.toLowerCase())
    setKey(key, updated.join(','))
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

  const effectiveSort = sortParam || (q ? 'relevance' : 'asset_key')
  const sharedFilterParams: Omit<CatalogListParams, 'limit' | 'offset' | 'sort'> = useMemo(
    () => ({
      q: q || undefined,
      platform: filterState.platforms.join(',') || undefined,
      asset_type: filterState.assetTypes.join(',') || undefined,
      domain: filterState.domains.join(',') || undefined,
      service: filterState.services.join(',') || undefined,
      database: filterState.databases.join(',') || undefined,
      schema: filterState.schemas.join(',') || undefined,
      owner: filterState.owners.join(',') || undefined,
      tier: filterState.tiers.join(',') || undefined,
      certification: filterState.certifications.join(',') || undefined,
      tag: filterState.tags.join(',') || undefined,
      glossary_term: filterState.glossaryTerms.join(',') || undefined,
      data_product: filterState.dataProducts.join(',') || undefined,
      run_status: filterState.runStatuses.join(',') || undefined,
      policy_kind: filterState.policyKinds.join(',') || undefined,
      pii: filterState.pii || undefined,
      has_policy: filterState.hasPolicy || undefined,
      is_secure: filterState.isSecure || undefined,
    }),
    [q, filterState],
  )

  const listParams: CatalogListParams = useMemo(
    () => ({
      ...sharedFilterParams,
      search_mode: q ? searchMode : undefined,
      sort: sortParam || undefined,
      limit: pageSize,
      offset,
    }),
    [sharedFilterParams, q, searchMode, sortParam, offset],
  )

  const facetsQuery = useQuery({
    queryKey: ['catalog-facets', sharedFilterParams],
    queryFn: ({ signal }) => api.catalogFacets(sharedFilterParams, signal),
    enabled: canRead,
    placeholderData: keepPreviousData,
    retry: false,
  })

  const list = useQuery({
    queryKey: ['catalog-assets', listParams],
    queryFn: ({ signal }) => api.catalogAssets(listParams, signal),
    enabled: canRead && filterState.entity === 'assets',
    placeholderData: keepPreviousData,
    retry: false,
  })

  const columnsQuery = useQuery({
    queryKey: ['catalog-columns-search', q, searchMode, filterState.platforms, filterState.domains, filterState.dataProducts, filterState.owners, filterState.tags, filterState.certifications, offset],
    queryFn: ({ signal }) =>
      api.catalogColumnsSearch(
        {
          q: q || undefined,
          search_mode: q ? searchMode : undefined,
          platform: filterState.platforms.join(',') || undefined,
          domain: filterState.domains.join(',') || undefined,
          data_product: filterState.dataProducts.join(',') || undefined,
          owner: filterState.owners.join(',') || undefined,
          tag: filterState.tags.join(',') || undefined,
          certification: filterState.certifications.join(',') || undefined,
          limit: pageSize,
          offset,
        },
        signal,
      ),
    enabled: canRead && filterState.entity === 'columns',
    placeholderData: keepPreviousData,
    retry: false,
  })

  const glossaryQuery = useQuery({
    queryKey: ['explore-glossary', q, filterState.domains[0] ?? '', offset],
    queryFn: ({ signal }) =>
      api.glossaryTerms(
        {
          q: q || undefined,
          domain: filterState.domains[0] || undefined,
          limit: pageSize,
          offset,
        },
        signal,
      ),
    enabled: canRead && filterState.entity === 'glossary',
    placeholderData: keepPreviousData,
    retry: false,
  })

  const tagsQuery = useQuery({
    queryKey: ['tag-groups'],
    queryFn: api.tagGroups,
    enabled: canRead && filterState.entity === 'tags',
    staleTime: 2 * 60_000,
    retry: false,
  })

  const domainsQuery = useQuery({
    queryKey: ['catalog-summary'],
    queryFn: api.catalogSummary,
    enabled: canRead && filterState.entity === 'domains',
    staleTime: 2 * 60_000,
    retry: false,
  })

  const facets = facetsQuery.data
  const allPlatformsTotal = facets?.platforms_total ?? facets?.total ?? 0

  const filteredTags = useMemo(() => {
    const groups = tagsQuery.data?.groups ?? []
    const needle = q.trim().toLowerCase()
    const flat = groups.flatMap((g) =>
      (g.tags ?? []).map((t) => ({
        ...t,
        group_name: g.name,
        group_slug: g.slug,
      })),
    )
    if (!needle) return flat
    return flat.filter(
      (t) =>
        t.name.toLowerCase().includes(needle) ||
        t.fqn.toLowerCase().includes(needle) ||
        (t.description ?? '').toLowerCase().includes(needle) ||
        t.group_name.toLowerCase().includes(needle),
    )
  }, [tagsQuery.data, q])

  const filteredDomains = useMemo(() => {
    const byDomain = domainsQuery.data?.by_domain ?? []
    const counts = new Map(byDomain.map((d) => [d.domain_slug.toLowerCase(), d.count]))
    const merged = readDomains.map((d) => ({
      slug: d.domain_slug,
      name: d.domain_name || d.domain_slug,
      count: counts.get(d.domain_slug.toLowerCase()) ?? 0,
    }))
    for (const d of byDomain) {
      if (!merged.some((m) => m.slug.toLowerCase() === d.domain_slug.toLowerCase())) {
        merged.push({ slug: d.domain_slug, name: d.domain_name || d.domain_slug, count: d.count })
      }
    }
    const needle = q.trim().toLowerCase()
    const out = needle
      ? merged.filter((d) => d.name.toLowerCase().includes(needle) || d.slug.toLowerCase().includes(needle))
      : merged
    return out.sort((a, b) => b.count - a.count || a.name.localeCompare(b.name))
  }, [domainsQuery.data, readDomains, q])

  const chipList = useMemo(() => {
    const labelMap = (items?: Array<{ value: string; label: string }>) => {
      const m = new Map<string, string>()
      for (const item of items ?? []) m.set(item.value.toLowerCase(), item.label)
      return m
    }
    const domainLabels = labelMap(facets?.domains)
    const ownerLabels = labelMap(facets?.owners)
    const tagLabels = labelMap(facets?.tags)
    const dpLabels = labelMap(facets?.data_products)

    const chips: Array<{ id: string; label: string; onRemove: () => void }> = []
    if (filterState.entity !== 'assets') {
      chips.push({
        id: `entity:${filterState.entity}`,
        label: `Type: ${entityModeLabel(filterState.entity)}`,
        onRemove: () => selectEntity('assets'),
      })
    }
    for (const v of filterState.assetTypes) {
      chips.push({ id: `asset_type:${v}`, label: `Type: ${assetTypeLabel(v)}`, onRemove: () => removeMultiValue('asset_type', v) })
    }
    for (const v of filterState.platforms) {
      chips.push({ id: `platform:${v}`, label: `Platform: ${platformLabel(v)}`, onRemove: () => removeMultiValue('platform', v) })
    }
    for (const v of filterState.dataProducts) {
      chips.push({ id: `dp:${v}`, label: `Data Product: ${dpLabels.get(v.toLowerCase()) ?? v}`, onRemove: () => removeMultiValue('data_product', v) })
    }
    for (const v of filterState.owners) {
      chips.push({ id: `owner:${v}`, label: `Owner: ${ownerLabels.get(v.toLowerCase()) ?? (v === 'unassigned' ? 'Unassigned' : v)}`, onRemove: () => removeMultiValue('owner', v) })
    }
    for (const v of filterState.domains) {
      chips.push({ id: `domain:${v}`, label: `Domain: ${domainLabels.get(v.toLowerCase()) ?? v}`, onRemove: () => removeMultiValue('domain', v) })
    }
    for (const v of filterState.tags) {
      chips.push({ id: `tag:${v}`, label: `Tag: ${tagLabels.get(v.toLowerCase()) ?? v}`, onRemove: () => removeMultiValue('tag', v) })
    }
    for (const v of filterState.certifications) {
      chips.push({ id: `cert:${v}`, label: `Certification: ${certificationDisplayLabel(v)}`, onRemove: () => removeMultiValue('certification', v) })
    }
    for (const v of filterState.databases) {
      chips.push({ id: `database:${v}`, label: `Database/Workspace: ${v}`, onRemove: () => removeMultiValue('database', v) })
    }
    for (const v of filterState.schemas) {
      chips.push({ id: `schema:${v}`, label: `Schema: ${v}`, onRemove: () => removeMultiValue('schema', v) })
    }
    for (const v of filterState.tiers) {
      chips.push({ id: `tier:${v}`, label: `Tier: ${tierDisplayLabel(v)}`, onRemove: () => removeMultiValue('tier', v) })
    }
    for (const v of filterState.policyKinds) {
      chips.push({ id: `pkind:${v}`, label: `Policy: ${policyKindLabel(v)}`, onRemove: () => removeMultiValue('policy_kind', v) })
    }
    if (filterState.pii) chips.push({ id: 'pii', label: 'Contains PII', onRemove: () => setKey('pii', '') })
    if (filterState.hasPolicy) chips.push({ id: 'has_policy', label: 'Has Policy', onRemove: () => setKey('has_policy', '') })
    if (filterState.isSecure) chips.push({ id: 'is_secure', label: 'Secure Only', onRemove: () => setKey('is_secure', '') })
    return chips
  }, [facets, filterState]) // eslint-disable-line react-hooks/exhaustive-deps

  if (!canRead && readDomains.length === 0) return <ForbiddenPage />

  const assets: CatalogAssetListItem[] = list.data?.assets ?? []
  const columns: CatalogColumnSearchItem[] = columnsQuery.data?.columns ?? []
  const glossaryTerms: GlossaryTerm[] = glossaryQuery.data?.terms ?? []

  const activeTotal =
    filterState.entity === 'assets'
      ? (list.data?.total ?? 0)
      : filterState.entity === 'columns'
        ? (columnsQuery.data?.total ?? 0)
        : filterState.entity === 'glossary'
          ? (glossaryQuery.data?.total ?? 0)
          : filterState.entity === 'tags'
            ? filteredTags.length
            : filteredDomains.length

  const isLoadingResults =
    filterState.entity === 'assets'
      ? list.isLoading
      : filterState.entity === 'columns'
        ? columnsQuery.isLoading
        : filterState.entity === 'glossary'
          ? glossaryQuery.isLoading
          : filterState.entity === 'tags'
            ? tagsQuery.isLoading
            : domainsQuery.isLoading

  const isFetchingResults =
    filterState.entity === 'assets'
      ? list.isFetching
      : filterState.entity === 'columns'
        ? columnsQuery.isFetching
        : filterState.entity === 'glossary'
          ? glossaryQuery.isFetching
          : false

  const activeError =
    filterState.entity === 'assets'
      ? list.error
      : filterState.entity === 'columns'
        ? columnsQuery.error
        : filterState.entity === 'glossary'
          ? glossaryQuery.error
          : null

  const hasPrev = offset > 0
  const hasNext =
    (filterState.entity === 'assets' || filterState.entity === 'columns' || filterState.entity === 'glossary') &&
    offset + pageSize < activeTotal

  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-2xl font-bold tracking-tight">Explore</h1>
        <p className="text-sm text-slate-600 dark:text-slate-300">
          Discover datasets, charts, columns, glossary terms, tags, and domains across your platforms.
        </p>
      </div>

      {/* Main layout: Left Platform Icon Rail + Right Filter Bar & Results */}
      <div className="flex flex-col gap-5 lg:flex-row">
        {/* Left Sidebar: Platform Icon List with Filtered Totals */}
        <div className="lg:w-56 lg:shrink-0">
          <div className="lg:sticky lg:top-4">
            <ExplorePlatformRail
              platforms={facets?.platforms ?? []}
              totalAssets={allPlatformsTotal || (facets?.total ?? 0)}
              selectedPlatforms={filterState.platforms}
              isLoading={facetsQuery.isLoading}
              onTogglePlatform={(p) => toggleMulti('platform', p)}
              onClearPlatforms={() => setKey('platform', '')}
            />
          </div>
        </div>

        {/* Right Main Content */}
        <div className="min-w-0 flex-1 space-y-3.5">
          {/* Search + Sort */}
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
                placeholder={
                  filterState.entity === 'columns'
                    ? 'Search column names, descriptions, or parent table…'
                    : filterState.entity === 'glossary'
                      ? 'Search glossary terms and definitions…'
                      : filterState.entity === 'tags'
                        ? 'Search tags by name, FQN, or group…'
                        : filterState.entity === 'domains'
                          ? 'Search domains…'
                          : 'Search datasets, charts, columns, descriptions, tags…'
                }
                className="h-10 pl-9 pr-8"
                aria-label="Search catalog"
              />
              {qInput && (
                <button
                  type="button"
                  onClick={() => {
                    setQInput('')
                    setKey('q', '')
                  }}
                  aria-label="Clear search"
                  className="absolute right-2.5 top-1/2 -translate-y-1/2 rounded p-0.5 text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
            {(filterState.entity === 'assets' || filterState.entity === 'columns') && (
              <div
                className="inline-flex h-10 shrink-0 items-center rounded-lg border border-slate-200 bg-white p-0.5 text-xs dark:border-slate-700 dark:bg-slate-900"
                role="group"
                aria-label="Search mode"
                title="Hybrid combines BM25 lexical search with local ParadeDB vector similarity"
              >
                <button
                  type="button"
                  onClick={() => setKey('search_mode', '')}
                  aria-pressed={searchMode === 'hybrid'}
                  className={`inline-flex h-8 items-center gap-1 rounded-md px-2.5 font-medium transition-colors ${
                    searchMode === 'hybrid'
                      ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
                      : 'text-slate-500 hover:text-slate-800 dark:hover:text-slate-200'
                  }`}
                >
                  <Sparkles className="h-3 w-3" /> Hybrid
                </button>
                <button
                  type="button"
                  onClick={() => setKey('search_mode', 'lexical')}
                  aria-pressed={searchMode === 'lexical'}
                  className={`inline-flex h-8 items-center rounded-md px-2.5 font-medium transition-colors ${
                    searchMode === 'lexical'
                      ? 'bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100'
                      : 'text-slate-500 hover:text-slate-800 dark:hover:text-slate-200'
                  }`}
                >
                  Exact
                </button>
              </div>
            )}
            {filterState.entity === 'assets' && (
              <div className="w-full sm:w-[190px] sm:shrink-0">
                <SelectMenu
                  value={effectiveSort}
                  onValueChange={(v) => setKey('sort', v === (q ? 'relevance' : 'asset_key') ? '' : v)}
                  ariaLabel="Sort results"
                  size="md"
                  className="w-full"
                  options={[
                    { value: 'relevance', label: 'Relevance / Key' },
                    { value: 'name', label: 'Name (A–Z)' },
                    { value: 'updated_at', label: 'Recently Updated' },
                    { value: 'columns_desc', label: 'Most Columns' },
                  ]}
                />
              </div>
            )}
          </div>

          {/* Top Horizontal Filter Bar (DataHub + OpenMetadata spec) */}
          <ExploreTopFilterBar
            facets={facets}
            state={filterState}
            onSelectEntity={selectEntity}
            onSetAssetTypes={setAssetTypes}
            onToggleAssetType={(t) => toggleMulti('asset_type', t)}
            onToggleGroupTypes={(group) => setAssetTypes(toggleGroupTypes(filterState.assetTypes, group))}
            onToggleMulti={toggleMulti}
            onClearKey={(k) => setKey(k, '')}
            onToggleBool={(k, next) => setKey(k, next ? 'true' : '')}
          />

          {/* Active Filter Chips */}
          {chipList.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-slate-200/80 bg-slate-50/70 px-2.5 py-2 dark:border-slate-800 dark:bg-slate-900/40">
              {chipList.map((chip) => (
                <span
                  key={chip.id}
                  className="inline-flex items-center gap-1 rounded-full border border-emerald-200 bg-white px-2.5 py-0.5 text-[11px] font-medium text-slate-700 shadow-2xs dark:border-emerald-900 dark:bg-slate-900 dark:text-slate-200"
                >
                  {chip.label}
                  <button
                    type="button"
                    onClick={chip.onRemove}
                    aria-label={`Remove ${chip.label}`}
                    className="rounded-full p-0.5 text-slate-400 hover:bg-rose-50 hover:text-rose-600 dark:hover:bg-rose-950/40"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              ))}
              <button
                type="button"
                onClick={clearAll}
                className="ml-1 text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
              >
                Clear all
              </button>
            </div>
          )}

          {/* Result count & View Switcher */}
          <div className="flex items-center justify-between gap-2 text-xs text-slate-500">
            <span className="flex items-center gap-2">
              {isLoadingResults
                ? 'Searching…'
                : `${activeTotal} ${entityModeLabel(filterState.entity).toLowerCase()}${activeTotal === 1 ? '' : ''}`}
              {q ? ` for “${q}”` : ''}
              {q &&
                filterState.entity === 'assets' &&
                list.data?.search_mode === 'hybrid' && (
                  <Badge variant="palette" className="border-emerald-200 bg-emerald-50 !px-1.5 !py-0 !text-[10px] text-emerald-700 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-300">
                    Hybrid BM25 + Vector
                  </Badge>
                )}
              {q &&
                filterState.entity === 'columns' &&
                columnsQuery.data?.search_mode === 'hybrid' && (
                  <Badge variant="palette" className="border-emerald-200 bg-emerald-50 !px-1.5 !py-0 !text-[10px] text-emerald-700 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-300">
                    Hybrid Semantic
                  </Badge>
                )}
              {isFetchingResults && !isLoadingResults && (
                <span className="text-[11px] text-slate-400">Updating…</span>
              )}
            </span>
            {(filterState.entity === 'assets' || filterState.entity === 'columns') && (
              <div
                className="inline-flex h-10 shrink-0 items-center rounded-lg border border-slate-200 bg-white p-0.5 text-xs dark:border-slate-700 dark:bg-slate-900"
                role="group"
                aria-label="Search mode"
                title="Hybrid combines BM25 lexical search with local ParadeDB vector similarity"
              >
                <button
                  type="button"
                  onClick={() => setKey('search_mode', '')}
                  aria-pressed={searchMode === 'hybrid'}
                  className={`inline-flex h-8 items-center gap-1 rounded-md px-2.5 font-medium transition-colors ${
                    searchMode === 'hybrid'
                      ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
                      : 'text-slate-500 hover:text-slate-800 dark:hover:text-slate-200'
                  }`}
                >
                  <Sparkles className="h-3 w-3" /> Hybrid
                </button>
                <button
                  type="button"
                  onClick={() => setKey('search_mode', 'lexical')}
                  aria-pressed={searchMode === 'lexical'}
                  className={`inline-flex h-8 items-center rounded-md px-2.5 font-medium transition-colors ${
                    searchMode === 'lexical'
                      ? 'bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100'
                      : 'text-slate-500 hover:text-slate-800 dark:hover:text-slate-200'
                  }`}
                >
                  Exact
                </button>
              </div>
            )}
            {filterState.entity === 'assets' && (
              <div
                className="inline-flex rounded-md border border-slate-200 bg-white p-0.5 dark:border-slate-700 dark:bg-slate-900"
                role="group"
                aria-label="Result view"
              >
                <button
                  type="button"
                  onClick={() => setViewMode('grid')}
                  aria-label="Grid view"
                  aria-pressed={view === 'grid'}
                  className={`inline-flex h-7 w-8 items-center justify-center rounded ${
                    view === 'grid'
                      ? 'bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100'
                      : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
                  }`}
                >
                  <LayoutGrid className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  onClick={() => setViewMode('list')}
                  aria-label="List view"
                  aria-pressed={view === 'list'}
                  className={`inline-flex h-7 w-8 items-center justify-center rounded ${
                    view === 'list'
                      ? 'bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100'
                      : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
                  }`}
                >
                  <List className="h-3.5 w-3.5" />
                </button>
              </div>
            )}
          </div>

          {activeError && (
            <div className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300">
              <TriangleAlert className="h-4 w-4" />
              {activeError instanceof ApiError && activeError.status === 403
                ? '403 Forbidden — no metadata:read access.'
                : (activeError as Error).message}
            </div>
          )}

          {isLoadingResults && (
            <div className="grid gap-3 md:grid-cols-2">
              {[0, 1, 2, 3, 4, 5].map((i) => <SkeletonCard key={i} />)}
            </div>
          )}

          {/* Entity: Assets (Datasets & Charts) */}
          {!isLoadingResults && filterState.entity === 'assets' && (
            assets.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-300 bg-white p-10 text-center dark:border-slate-700 dark:bg-slate-900">
                <Database className="h-10 w-10 text-slate-300 dark:text-slate-600" />
                <h3 className="mt-3 text-sm font-semibold">No assets found</h3>
                <p className="mt-1 text-xs text-slate-500">
                  {chipList.length > 0 || q ? 'Try adjusting your search or clearing filters.' : 'No assets have been ingested yet.'}
                </p>
                {(chipList.length > 0 || q) && (
                  <Button variant="outline" size="sm" className="mt-3" onClick={() => { clearAll(); setQInput('') }}>
                    Reset filters
                  </Button>
                )}
              </div>
            ) : view === 'grid' ? (
              <div className="grid gap-3 md:grid-cols-2">
                {assets.map((a) => <AssetCard key={a.id} a={a} />)}
              </div>
            ) : (
              <div className="divide-y divide-slate-100 rounded-xl border border-slate-200 bg-white py-1 shadow-xs dark:divide-slate-800 dark:border-slate-800 dark:bg-slate-900">
                {assets.map((a) => <AssetRow key={a.id} a={a} />)}
              </div>
            )
          )}

          {/* Entity: Columns */}
          {!isLoadingResults && filterState.entity === 'columns' && (
            columns.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-300 bg-white p-10 text-center dark:border-slate-700 dark:bg-slate-900">
                <Columns3 className="h-10 w-10 text-slate-300 dark:text-slate-600" />
                <h3 className="mt-3 text-sm font-semibold">No columns found</h3>
                <p className="mt-1 text-xs text-slate-500">Try a different column keyword or clear active filters.</p>
              </div>
            ) : (
              <div className="divide-y divide-slate-100 rounded-xl border border-slate-200 bg-white shadow-xs dark:divide-slate-800 dark:border-slate-800 dark:bg-slate-900">
                {columns.map((c) => <ColumnResultRow key={c.id} c={c} />)}
              </div>
            )
          )}

          {/* Entity: Glossary Terms */}
          {!isLoadingResults && filterState.entity === 'glossary' && (
            glossaryTerms.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-300 bg-white p-10 text-center dark:border-slate-700 dark:bg-slate-900">
                <BookOpen className="h-10 w-10 text-slate-300 dark:text-slate-600" />
                <h3 className="mt-3 text-sm font-semibold">No glossary terms found</h3>
                <p className="mt-1 text-xs text-slate-500">Create glossary terms under Governance → Glossary.</p>
              </div>
            ) : (
              <div className="grid gap-3 md:grid-cols-2">
                {glossaryTerms.map((t) => <GlossaryResultCard key={t.id} t={t} />)}
              </div>
            )
          )}

          {/* Entity: Tags */}
          {!isLoadingResults && filterState.entity === 'tags' && (
            filteredTags.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-300 bg-white p-10 text-center dark:border-slate-700 dark:bg-slate-900">
                <TagIcon className="h-10 w-10 text-slate-300 dark:text-slate-600" />
                <h3 className="mt-3 text-sm font-semibold">No tags found</h3>
              </div>
            ) : (
              <div className="grid gap-3 md:grid-cols-2">
                {filteredTags.map((t) => (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => navigate(`/explore?tag=${encodeURIComponent(t.fqn)}`)}
                    className="group rounded-xl border border-slate-200 bg-white p-4 text-left shadow-xs transition-colors hover:border-emerald-400 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-emerald-700"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <TagChip
                        tag={{
                          name: t.name,
                          fqn: t.fqn,
                          group_name: t.group_name,
                          group_slug: t.group_slug,
                          color_key: t.color_key,
                          description: t.description,
                        }}
                      />
                      <span className="text-xs font-medium text-emerald-700 tabular-nums dark:text-emerald-400">
                        {t.usage_count ?? 0} assets
                      </span>
                    </div>
                    <div className="mt-2 font-mono text-[11px] text-slate-400">{t.fqn}</div>
                    {t.description && (
                      <p className="mt-1 line-clamp-2 text-xs text-slate-600 dark:text-slate-400">{t.description}</p>
                    )}
                  </button>
                ))}
              </div>
            )
          )}

          {/* Entity: Domains */}
          {!isLoadingResults && filterState.entity === 'domains' && (
            filteredDomains.length === 0 ? (
              <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-slate-300 bg-white p-10 text-center dark:border-slate-700 dark:bg-slate-900">
                <Globe className="h-10 w-10 text-slate-300 dark:text-slate-600" />
                <h3 className="mt-3 text-sm font-semibold">No domains found</h3>
              </div>
            ) : (
              <div className="grid gap-3 md:grid-cols-2 lg:grid-cols-3">
                {filteredDomains.map((d) => (
                  <button
                    key={d.slug}
                    type="button"
                    onClick={() => navigate(`/explore?domain=${encodeURIComponent(d.slug)}`)}
                    className="group rounded-xl border border-slate-200 bg-white p-4 text-left shadow-xs transition-colors hover:border-emerald-400 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-emerald-700"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-2 text-sm font-semibold text-emerald-700 group-hover:underline dark:text-emerald-400">
                        <Globe className="h-4 w-4" />
                        {d.name}
                      </span>
                      <span className="rounded-full bg-slate-100 px-2 py-0.5 text-xs font-semibold tabular-nums text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                        {d.count}
                      </span>
                    </div>
                    <div className="mt-1.5 font-mono text-[11px] text-slate-400">{d.slug}</div>
                  </button>
                ))}
              </div>
            )
          )}

          {/* Pagination */}
          {(filterState.entity === 'assets' || filterState.entity === 'columns' || filterState.entity === 'glossary') &&
            activeTotal > pageSize && (
              <div className="flex items-center justify-between text-sm text-slate-500">
                <span>
                  Showing {activeTotal === 0 ? 0 : offset + 1}–{Math.min(offset + pageSize, activeTotal)} of {activeTotal}
                </span>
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
