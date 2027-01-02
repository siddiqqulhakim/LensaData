import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from 'react-router-dom'
import {
  ArrowLeft,
  BarChart3,
  BookOpenText,
  CheckCircle2,
  ChevronRight,
  Clock,
  Copy,
  Database,
  FileCode2,
  GitBranch,
  Layers,
  Lock,
  Plus,
  Shield,
  Sparkles,
  Table2,
  TriangleAlert,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { AssetEditRequest, ImpactSummary, TagItem } from '@/api/client'
import { PlatformIcon } from '@/components/platform-icon'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { GlossaryChip, GlossaryTermPicker, MultiTagPicker, SearchableCombobox, SelectMenu, TagChip } from '@/components/ui/pickers'
import { ProfileTab } from '@/components/asset-detail/profile-tab'
import { PropertiesTab } from '@/components/asset-detail/properties-tab'
import { SampleDataTab } from '@/components/asset-detail/sample-data-tab'
import { SampleQueriesPanel } from '@/components/asset-detail/sample-queries-panel'
import { SchemaTab } from '@/components/asset-detail/schema-tab'
import { SecurityTab } from '@/components/asset-detail/security-tab'
import { HistoryTab } from '@/components/asset-detail/history-tab'
import { DocumentationTab } from '@/components/documentation/documentation-tab'
import { cloneEdits, emptyEdits, tagIdOf, type DbtMeta, type Edits } from '@/components/asset-detail/types'
import { useAuth, useHasPermissionAnywhere, hasRoleBinding } from '@/hooks/auth'
import { useCopy } from '@/hooks/use-copy'
import { useToast } from '@/hooks/use-toast'
import {
  approvalStatusBadgeClass,
  certificationBadgeClass,
  domainBadgeClass,
  policyKindBadgeClass,
  qualityStatusBadgeClass,
  runStatusBadgeClass,
  secureBadgeClass,
  sourceOriginBadgeClass,
  tierBadgeClass,
  typeBadgeClass,
} from '@/lib/badges'
import { formatDateTime, relativeTime, cn } from '@/lib/utils'
import { ForbiddenPage } from '@/pages/errors'

const LineageFlowExplorer = lazy(() => import('@/components/lineage-flow'))
const QualityExplorer = lazy(() => import('@/components/quality-explorer'))

type Tab = 'schema' | 'quality' | 'profile' | 'properties' | 'sql' | 'lineage' | 'security' | 'sample-data' | 'documentation' | 'history'
const TAB_KEYS: Tab[] = ['schema', 'quality', 'profile', 'properties', 'sql', 'lineage', 'security', 'sample-data', 'documentation', 'history']

const tierLabels: Record<string, string> = {
  '': 'No tier',
  tier_1: 'Tier 1 (Critical)',
  tier_2: 'Tier 2 (Standard)',
  tier_3: 'Tier 3 (Low)',
}

const certLabels: Record<string, string> = {
  none: 'None',
  verified: 'Verified',
  deprecated: 'Deprecated',
}

function tierLabel(v?: string | null): string {
  return tierLabels[v ?? ''] ?? v ?? 'No tier'
}

function certLabel(v?: string | null): string {
  return certLabels[v ?? 'none'] ?? v ?? 'None'
}

export default function AssetDetailPage() {
  const params = useParams<{ fqn: string; tab?: string }>()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { me } = useAuth()
  const toast = useToast()
  const copy = useCopy()
  const canWrite = useHasPermissionAnywhere('metadata:write')
  const fqn = params.fqn ? decodeURIComponent(params.fqn) : ''
  const tab: Tab = TAB_KEYS.includes(params.tab as Tab) ? (params.tab as Tab) : 'schema'
  const setTab = (next: Tab) => navigate(`/table/${encodeURIComponent(fqn)}/${next}`, { replace: true })
  const [depth, setDepth] = useState(5)
  const [edits, setEdits] = useState<Edits>(emptyEdits)
  const [saveError, setSaveError] = useState<string | null>(null)
  const [columnSearch, setColumnSearch] = useState('')
  const [columnSort, setColumnSort] = useState<'ordinal' | 'name' | 'type'>('ordinal')
  const [sqlMode, setSqlMode] = useState<'compiled' | 'raw' | 'ddl' | 'sample-queries'>('raw')
  const [expandedDesc, setExpandedDesc] = useState<Record<string, boolean>>({})

  const detail = useQuery({
    queryKey: ['catalog-asset-by-fqn', fqn, depth],
    queryFn: () => api.catalogAssetByFqn(fqn, depth),
    enabled: Boolean(fqn),
    retry: false,
  })
  const id = detail.data?.asset.id
  const assetDomainSlug = detail.data?.asset.domain_slug ?? null
  const isAdminGlobal = hasRoleBinding(me, ['admin'])
  const isDomainOwner = hasRoleBinding(me, ['data_owner'], assetDomainSlug)
  const canEdit =
    Boolean(id) &&
    canWrite &&
    hasRoleBinding(me, ['admin', 'data_owner', 'data_steward', 'data_engineer', 'custodian'], assetDomainSlug) &&
    (isAdminGlobal || (me?.role_bindings.some((b) => !b.domain_id || b.domain_slug === assetDomainSlug) ?? false))

  const impact = useQuery({
    queryKey: ['asset-impact', id, depth],
    queryFn: () => api.assetImpact(id!, depth),
    enabled: Boolean(id) && tab === 'lineage',
    retry: false,
  })
  const governanceUsers = useQuery({
    queryKey: ['governance-users'],
    queryFn: api.governanceUsers,
    enabled: canEdit,
    staleTime: 5 * 60_000,
    retry: false,
  })
  const tagGroups = useQuery({
    queryKey: ['tag-groups'],
    queryFn: api.tagGroups,
    enabled: canEdit,
    staleTime: 5 * 60_000,
    retry: false,
  })
  const qualitySummary = useQuery({
    queryKey: ['asset-quality-summary', id],
    queryFn: () => api.assetQualitySummary(id!),
    enabled: Boolean(id),
    retry: false,
  })
  const assetDqScore = useQuery({
    queryKey: ['asset-dq-score', id],
    queryFn: () => api.assetDqScore(id!),
    enabled: Boolean(id),
    retry: false,
  })
  const allApprovals = useQuery({
    queryKey: ['approvals-for-asset', id],
    queryFn: () => api.approvals({ limit: 100 }),
    enabled: Boolean(id),
    retry: false,
  })
  const glossaryTerms = useQuery({
    queryKey: ['glossary-terms-picker'],
    queryFn: () => api.glossaryTerms({ limit: 100 }),
    enabled: canEdit,
    staleTime: 5 * 60_000,
    retry: false,
  })
  const profile = useQuery({
    queryKey: ['asset-profile', id],
    queryFn: () => api.assetProfile(id!),
    enabled: Boolean(id) && tab === 'profile',
    retry: false,
  })
  const securityDetail = useQuery({
    queryKey: ['asset-security', id],
    queryFn: () => api.assetSecurity(id!),
    enabled: Boolean(id) && tab === 'security',
    retry: false,
  })
  const sampleData = useQuery({
    queryKey: ['asset-sample-data', id],
    queryFn: () => api.assetSampleData(id!),
    enabled: Boolean(id) && tab === 'sample-data',
    retry: false,
  })
  const sampleQueries = useQuery({
    queryKey: ['asset-sample-queries', id],
    queryFn: () => api.assetSampleQueries(id!),
    enabled: Boolean(id) && tab === 'sql',
    retry: false,
  })
  const similarAssets = useQuery({
    queryKey: ['asset-similar', id],
    queryFn: () => api.catalogAssetSimilar(id!, 5),
    enabled: Boolean(id),
    staleTime: 2 * 60_000,
    retry: false,
  })
  const assetSuggestions = useQuery({
    queryKey: ['asset-suggestions', id],
    queryFn: () => api.catalogAssetSuggestions(id!),
    enabled: Boolean(id),
    staleTime: 2 * 60_000,
    retry: false,
  })

  useEffect(() => {
    setEdits(emptyEdits)
    setSaveError(null)
    setColumnSearch('')
    setExpandedDesc({})
  }, [fqn])

  const pendingTypes = useMemo(() => {
    const set = new Set<string>()
    for (const r of allApprovals.data?.requests ?? []) {
      if (r.target_id === id && r.status.startsWith('pending')) set.add(r.request_type)
    }
    return set
  }, [allApprovals.data, id])

  const patch = useCallback((mut: (e: Edits) => void) => {
    setEdits((prev) => {
      const next = cloneEdits(prev)
      mut(next)
      return next
    })
  }, [])

  const handleToggleDesc = useCallback((colName: string) => {
    setExpandedDesc((m) => ({ ...m, [colName]: !m[colName] }))
  }, [])

  const handleChangeColDesc = useCallback(
    (colName: string, value: string) => {
      patch((x) => {
        x.column_desc[colName] = value
      })
    },
    [patch],
  )

  const tagMutation = useMutation({
    mutationFn: async (op: { type: 'assign' | 'unassign'; tagId: string; columnName?: string; replace?: boolean }) => {
      if (op.type === 'assign') {
        await api.assetTagAssign(id!, { tag_id: op.tagId, column_name: op.columnName ?? null, replace_in_group: op.replace })
        return
      }
      await api.assetTagUnassign(id!, op.tagId, op.columnName)
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['catalog-asset-by-fqn', fqn] })
      await queryClient.invalidateQueries({ queryKey: ['asset-suggestions', id] })
      await queryClient.invalidateQueries({ queryKey: ['tag-groups'] })
      toast.success('Tags updated.')
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const save = useMutation({
    mutationFn: () => {
      const body: AssetEditRequest = { base_edit_version: detail.data!.asset.edit_version ?? 1 }
      if (edits.description !== undefined) body.description = edits.description
      if (edits.tier !== undefined) body.tier = edits.tier as AssetEditRequest['tier']
      if (edits.certification_status !== undefined) body.certification_status = edits.certification_status as AssetEditRequest['certification_status']
      if (edits.owner_user_id !== undefined) body.owner_user_id = edits.owner_user_id
      if (edits.steward_user_id !== undefined) body.steward_user_id = edits.steward_user_id
      const colNames = Object.keys(edits.column_desc)
      if (colNames.length) {
        body.columns = colNames.map((name) => ({ name, description: edits.column_desc[name] ?? undefined }))
      }
      if (edits.glossary_add.length) body.glossary_add = edits.glossary_add
      if (edits.glossary_remove.length) body.glossary_remove = edits.glossary_remove
      return api.assetEdits(id!, body)
    },
    onSuccess: async (res) => {
      setSaveError(null)
      setEdits(emptyEdits)
      if (res.mode === 'pending_approval') {
        toast.info('Approval request submitted.')
        await queryClient.invalidateQueries({ queryKey: ['approvals-for-asset', id] })
        if (res.approval_request_id) navigate(`/approvals/${res.approval_request_id}`)
        return
      }
      toast.success('Changes saved.')
      await queryClient.invalidateQueries({ queryKey: ['catalog-asset-by-fqn', fqn] })
      await queryClient.invalidateQueries({ queryKey: ['approvals-for-asset', id] })
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? `${err.status} ${err.code}: ${err.message}` : String(err)
      setSaveError(msg)
      toast.error(msg)
    },
  })

  const filteredColumns = useMemo(() => {
    const q = columnSearch.trim().toLowerCase()
    const all = detail.data?.columns ?? []
    let list = all.filter(
      (c) => !q || c.name.toLowerCase().includes(q) || (c.description ?? '').toLowerCase().includes(q) || (c.data_type ?? '').toLowerCase().includes(q),
    )
    if (columnSort === 'name') list = [...list].sort((a, b) => a.name.localeCompare(b.name))
    else if (columnSort === 'type') list = [...list].sort((a, b) => (a.data_type ?? '').localeCompare(b.data_type ?? '') || a.name.localeCompare(b.name))
    else list = [...list].sort((a, b) => (a.ordinal_position ?? 9999) - (b.ordinal_position ?? 9999))
    return list
  }, [detail.data, columnSearch, columnSort])

  const allTermsMap = useMemo(
    () => new Map((glossaryTerms.data?.terms ?? []).map((t) => [t.id, t])),
    [glossaryTerms.data],
  )
  const termsForPicker = useMemo(
    () => (glossaryTerms.data?.terms ?? []).map((t) => ({ id: t.id, name: t.name, status: t.status, slug: t.slug })),
    [glossaryTerms.data],
  )
  const groups = useMemo(() => tagGroups.data?.groups ?? [], [tagGroups.data])

  const assignTag = useCallback(
    (columnName: string | null, tag: { id: string; mutually_exclusive: boolean }) => {
      tagMutation.mutate({ type: 'assign', tagId: tag.id, columnName: columnName ?? undefined, replace: tag.mutually_exclusive })
    },
    [tagMutation],
  )

  const unassignTag = useCallback(
    (columnName: string | null, tag: TagItem) => {
      tagMutation.mutate({ type: 'unassign', tagId: tagIdOf(tag), columnName: columnName ?? undefined })
    },
    [tagMutation],
  )

  const assetTerms = detail.data?.glossary_terms
  const toggleGlossary = useCallback(
    (termId: string, columnName: string) => {
      const existing = (assetTerms ?? []).find((t) => t.term_id === termId && (t.column_name || '') === columnName)
      if (existing) {
        patch((x) => {
          if (x.glossary_remove.includes(existing.link_id)) {
            x.glossary_remove = x.glossary_remove.filter((lid) => lid !== existing.link_id)
          } else {
            x.glossary_remove.push(existing.link_id)
          }
        })
        return
      }
      patch((x) => {
        if (!x.glossary_add.some((g) => g.term_id === termId && g.column_name === columnName)) {
          x.glossary_add.push({ term_id: termId, column_name: columnName })
        }
      })
    },
    [assetTerms, patch],
  )

  if (detail.isError) {
    if (detail.error instanceof ApiError && detail.error.status === 403) return <ForbiddenPage />
    if (detail.error instanceof ApiError && detail.error.status === 404) {
      return (
        <div className="space-y-4">
          <Link to="/explore" className="text-sm text-emerald-600 hover:underline">← Back to Explore</Link>
          <Card><CardContent className="flex items-center gap-2 p-6 text-sm text-rose-600"><TriangleAlert className="h-4 w-4" /> Asset not found.</CardContent></Card>
        </div>
      )
    }
  }
  if (detail.isLoading || !detail.data) return <DetailSkeleton />

  const { asset, columns, glossary_terms: rawAssetTerms, asset_tags: assetTagItems, security, semantic_view: semanticView } = detail.data
  const domainLabel = asset.domain_name || asset.domain_slug || ''
  const canDirect = Boolean(asset.can_direct_save) || isAdminGlobal || isDomainOwner

  const dirtyCount =
    (edits.description !== undefined && edits.description !== asset.description ? 1 : 0) +
    (edits.tier !== undefined ? 1 : 0) +
    (edits.certification_status !== undefined ? 1 : 0) +
    (edits.owner_user_id !== undefined ? 1 : 0) +
    (edits.steward_user_id !== undefined ? 1 : 0) +
    Object.keys(edits.column_desc).length +
    edits.glossary_add.length +
    edits.glossary_remove.length
  const dirty = dirtyCount > 0

  const pendingBadge = (type: string) =>
    pendingTypes.has(type) ? (
      <Badge variant="palette" className={`${approvalStatusBadgeClass('pending_steward')} !text-[10px]`}>pending approval</Badge>
    ) : null

  const currentTier = edits.tier ?? asset.tier ?? ''
  const currentCert = edits.certification_status ?? asset.certification_status ?? 'none'
  const currentOwner = edits.owner_user_id ?? asset.explicit_owner_user_id ?? ''
  const currentSteward = edits.steward_user_id ?? asset.explicit_steward_user_id ?? ''
  const currentDesc = edits.description ?? asset.description

  const linkedTerms = rawAssetTerms.filter((t) => !edits.glossary_remove.includes(t.link_id))
  const assetTermsLinked = linkedTerms.filter((t) => !t.column_name)

  const dbtMeta = (asset.meta ?? {}) as DbtMeta
  const compiledCode = dbtMeta.dbt?.compiled_code ?? ''
  const rawCode = dbtMeta.dbt?.raw_code ?? ''
  const ddlCode = asset.ddl ?? ''
  const sqlModes: { key: 'raw' | 'compiled' | 'ddl' | 'sample-queries'; label: string; content: string }[] = []
  if (rawCode) sqlModes.push({ key: 'raw', label: 'Raw', content: rawCode })
  if (compiledCode) sqlModes.push({ key: 'compiled', label: 'Compiled', content: compiledCode })
  if (ddlCode) sqlModes.push({ key: 'ddl', label: 'DDL (Snowflake)', content: ddlCode })
  const sqCount = sampleQueries.data?.queries.length ?? 0
  sqlModes.push({ key: 'sample-queries', label: sqCount > 0 ? `Sample Queries (${sqCount})` : 'Sample Queries', content: '' })
  const initialSqlMode = sqlModes.some((m) => m.key === sqlMode) ? sqlMode : (rawCode ? 'raw' : compiledCode ? 'compiled' : ddlCode ? 'ddl' : 'sample-queries')
  const activeSql = sqlModes.find((m) => m.key === initialSqlMode)?.content ?? ''

  const users = governanceUsers.data?.users ?? []
  const ownerOptions = [
    { value: '', label: `Inherit from domain${domainLabel ? ` (${domainLabel})` : ''}` },
    ...users.map((u) => ({ value: u.id, label: u.display_name, badge: u.is_active === false ? 'placeholder' : undefined })),
  ]
  const tierOptions = [
    { value: '', label: 'No tier' },
    { value: 'tier_1', label: 'Tier 1 (Critical)' },
    { value: 'tier_2', label: 'Tier 2 (Standard)' },
    { value: 'tier_3', label: 'Tier 3 (Low)' },
  ]
  const certOptions = [
    { value: 'none', label: 'None' },
    { value: 'verified', label: 'Verified' },
    { value: 'deprecated', label: 'Deprecated' },
  ]
  const assetAssignedFqns = new Set((assetTagItems ?? []).map((t) => t.fqn))

  return (
    <div className="space-y-4 pb-24">
      <nav className="flex flex-wrap items-center gap-1 text-xs text-slate-500" aria-label="Breadcrumb">
        <Link to="/explore" className="inline-flex items-center gap-1 hover:text-emerald-700 dark:hover:text-emerald-400">
          <ArrowLeft className="h-3.5 w-3.5" /> Explore
        </Link>
        <ChevronRight className="h-3 w-3" />
        {(() => {
          const parts = (asset.fqn || asset.asset_key).split('.')
          const service = parts[0] ?? ''
          const database = parts[1] ?? asset.database_name ?? ''
          const schemaName = parts[2] ?? asset.schema_name ?? ''
          const tableName = parts[3] ?? asset.name
          return (
            <>
              <Link to={`/explore?service=${encodeURIComponent(service)}`} className="hover:text-emerald-700 dark:hover:text-emerald-400">{service}</Link>
              <ChevronRight className="h-3 w-3" />
              <Link to={`/explore?service=${encodeURIComponent(service)}&database=${encodeURIComponent(database)}`} className="hover:text-emerald-700 dark:hover:text-emerald-400">{database}</Link>
              <ChevronRight className="h-3 w-3" />
              <Link to={`/explore?service=${encodeURIComponent(service)}&database=${encodeURIComponent(database)}&schema=${encodeURIComponent(schemaName)}`} className="hover:text-emerald-700 dark:hover:text-emerald-400">{schemaName}</Link>
              <ChevronRight className="h-3 w-3" />
              <span className="font-medium text-slate-700 dark:text-slate-300">{tableName}</span>
            </>
          )
        })()}
      </nav>

      <div className="flex flex-col gap-5 xl:flex-row">
        <div className="min-w-0 flex-1 space-y-4">
          <Card>
            <CardHeader className="pb-3">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="min-w-0">
                  <CardTitle className="flex flex-wrap items-center gap-2 text-xl">
                    <span className={asset.name.includes('_') ? 'font-mono' : ''}>{asset.name}</span>
                    <button
                      type="button"
                      onClick={() => copy(asset.asset_key, 'Asset key')}
                      aria-label="Copy asset key"
                      title="Copy asset key"
                      className="rounded p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800"
                    >
                      <Copy className="h-3.5 w-3.5" />
                    </button>
                  </CardTitle>
                  <div className="mt-0.5 break-all font-mono text-[11px] text-slate-500">{asset.asset_key}</div>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  <Badge variant="palette" className={typeBadgeClass(asset.asset_type)}>{asset.asset_type}</Badge>
                  {asset.is_secure && (
                    <Badge variant="palette" className={secureBadgeClass} title="Snowflake Secure Object">
                      <span className="inline-flex items-center gap-1"><Lock className="h-3 w-3" /> Secure</span>
                    </Badge>
                  )}
                  {security && security.policy_count > 0 && (
                    <button type="button" onClick={() => setTab('security')} className="focus:outline-none">
                      <Badge variant="palette" className={policyKindBadgeClass('MASKING_POLICY')} title="View policies applied in Security tab">
                        <span className="inline-flex items-center gap-1"><Shield className="h-3 w-3" /> {security.policy_count} {security.policy_count === 1 ? 'Policy' : 'Policies'}</span>
                      </Badge>
                    </button>
                  )}
                  {asset.source_origin.map((o) => (
                    <Badge key={o} variant="palette" className={sourceOriginBadgeClass(o)}>
                      <span className="inline-flex items-center gap-1"><PlatformIcon platform={o} className="h-3 w-3" />{o}</span>
                    </Badge>
                  ))}
                  {assetDqScore.data?.overall ? (
                    <button type="button" onClick={() => setTab('quality')} className="focus:outline-none">
                      <Badge variant="palette" className={qualityStatusBadgeClass(assetDqScore.data.overall.status)} title={`DQ_CURRENT_SCORE (${assetDqScore.data.overall.source_system})`}>
                        DQ {assetDqScore.data.overall.score_pct != null ? `${assetDqScore.data.overall.score_pct.toFixed(1)}%` : assetDqScore.data.overall.status}
                      </Badge>
                    </button>
                  ) : qualitySummary.data && qualitySummary.data.total > 0 ? (
                    <Badge variant="palette" className={qualityStatusBadgeClass(qualitySummary.data.fail > 0 ? 'fail' : 'pass')}>
                      DQ {qualitySummary.data.pass}/{qualitySummary.data.total} pass
                    </Badge>
                  ) : null}
                  {asset.latest_run_status && (
                    <Badge variant="palette" className={runStatusBadgeClass(asset.latest_run_status)}>{asset.latest_run_status}</Badge>
                  )}
                  {asset.deleted_in_source_at && (
                    <Badge variant="palette" className="border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300" title={`Not seen in the latest source snapshot (${formatDateTime(asset.deleted_in_source_at)})`}>
                      Stale
                    </Badge>
                  )}
                </div>
              </div>
            </CardHeader>
            <CardContent className="space-y-3 pt-0">
              <div className="space-y-2">
                <div className="flex items-center gap-2 text-xs font-medium text-slate-500">
                  Description {pendingBadge('asset_metadata_edit')}
                </div>
                {canEdit ? (
                  <textarea
                    value={currentDesc}
                    onChange={(e) => patch((x) => { x.description = e.target.value })}
                    rows={3}
                    placeholder="Add a description…"
                    className="w-full rounded-md border border-transparent bg-transparent px-2 py-1.5 text-sm text-slate-700 transition-colors hover:border-slate-200 focus:border-slate-300 focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-400/40 dark:text-slate-300 dark:hover:border-slate-700 dark:focus:bg-slate-900"
                  />
                ) : (
                  <p className="text-sm text-slate-700 dark:text-slate-300">{asset.description || <span className="italic text-slate-400">No description yet</span>}</p>
                )}
              </div>

              {/* Horizontal governance metadata strip */}
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5 border-t border-slate-100 pt-3 text-xs dark:border-slate-800">
                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Domain</span>
                  {asset.domain_slug ? (
                    <Link to={`/explore?domain=${encodeURIComponent(asset.domain_slug)}`}>
                      <Badge variant="palette" className={cn('max-w-[240px] truncate', domainBadgeClass(asset.domain_slug))} title={domainLabel}>
                        {domainLabel}
                      </Badge>
                    </Link>
                  ) : <span className="text-slate-400">—</span>}
                </div>

                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Owner {pendingBadge('asset_ownership')}</span>
                  {canEdit ? (
                    <SearchableCombobox
                      value={currentOwner}
                      onValueChange={(v) => patch((x) => { x.owner_user_id = v })}
                      options={ownerOptions}
                      avatar
                      ariaLabel="Owner"
                      className="h-8 w-52 text-xs"
                    />
                  ) : (
                    <span className="flex items-center gap-1 font-medium text-slate-700 dark:text-slate-200">
                      <span className="flex h-4 w-4 items-center justify-center rounded-full bg-slate-200 text-[9px] font-semibold text-slate-600 dark:bg-slate-700 dark:text-slate-300">
                        {(asset.owner_name ?? '?').trim().charAt(0).toUpperCase()}
                      </span>
                      {asset.owner_name ?? '—'}
                    </span>
                  )}
                  {asset.owner_source === 'domain' && edits.owner_user_id === undefined && <span className="text-[10px] text-slate-400">inherited</span>}
                  {asset.owner_source === 'asset' && edits.owner_user_id === undefined && <span className="text-[10px] text-slate-400">override</span>}
                </div>

                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Steward {pendingBadge('asset_ownership')}</span>
                  {canEdit ? (
                    <SearchableCombobox
                      value={currentSteward}
                      onValueChange={(v) => patch((x) => { x.steward_user_id = v })}
                      options={ownerOptions}
                      avatar
                      ariaLabel="Steward"
                      className="h-8 w-52 text-xs"
                    />
                  ) : (
                    <span className="flex items-center gap-1 font-medium text-slate-700 dark:text-slate-200">
                      <span className="flex h-4 w-4 items-center justify-center rounded-full bg-slate-200 text-[9px] font-semibold text-slate-600 dark:bg-slate-700 dark:text-slate-300">
                        {(asset.steward_name ?? '?').trim().charAt(0).toUpperCase()}
                      </span>
                      {asset.steward_name ?? '—'}
                    </span>
                  )}
                  {asset.steward_source === 'domain' && edits.steward_user_id === undefined && <span className="text-[10px] text-slate-400">inherited</span>}
                  {asset.steward_source === 'asset' && edits.steward_user_id === undefined && <span className="text-[10px] text-slate-400">override</span>}
                </div>

                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Tier {pendingBadge('asset_ownership')}</span>
                  {canEdit ? (
                    <SelectMenu value={currentTier} onValueChange={(v) => patch((x) => { x.tier = v })} options={tierOptions} ariaLabel="Tier" size="sm" className="w-44 text-xs" />
                  ) : asset.tier ? (
                    <Badge variant="palette" className={tierBadgeClass(asset.tier)}>{tierLabel(asset.tier)}</Badge>
                  ) : <span className="text-slate-400">No tier</span>}
                </div>

                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Certification {pendingBadge('asset_certification')}</span>
                  {canEdit ? (
                    <SelectMenu value={currentCert} onValueChange={(v) => patch((x) => { x.certification_status = v })} options={certOptions} ariaLabel="Certification" size="sm" className="w-36 text-xs" />
                  ) : (
                    <Badge variant="palette" className={certificationBadgeClass(asset.certification_status)}>{certLabel(asset.certification_status)}</Badge>
                  )}
                </div>

                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Platform</span>
                  <span className="inline-flex items-center gap-1 font-medium capitalize text-slate-700 dark:text-slate-200">
                    <PlatformIcon platform={asset.platform} className="h-3.5 w-3.5" />
                    {asset.platform}
                  </span>
                </div>
                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Materialization</span>
                  <span className="font-medium text-slate-700 dark:text-slate-200">{asset.materialization ?? '—'}</span>
                </div>
                <div className="flex items-center gap-1.5">
                  <span className="text-slate-400">Last run</span>
                  <span className="font-medium text-slate-700 dark:text-slate-200" title={asset.latest_run_at ? formatDateTime(asset.latest_run_at) : ''}>
                    {asset.latest_run_at ? relativeTime(asset.latest_run_at) : '—'}
                    {asset.latest_run_duration_ms != null && (
                      <span className="ml-1 inline-flex items-center gap-0.5 text-slate-400"><Clock className="h-3 w-3" />{Math.round(asset.latest_run_duration_ms)} ms</span>
                    )}
                  </span>
                </div>
              </div>
            </CardContent>
          </Card>

          <div className="flex gap-1 overflow-x-auto border-b border-slate-200 dark:border-slate-800">
            {(
              [
                ['schema', `Schema (${columns.length})`, Table2],
                ['quality', 'Data Quality', CheckCircle2],
                ['profile', 'Profile', BarChart3],
                ['properties', 'Properties', Layers],
                ['sql', 'SQL', Database],
                ['lineage', 'Lineage', GitBranch],
                ['security', security && security.policy_count > 0 ? `Security (${security.policy_count})` : 'Security', Shield],
                ['sample-data', 'Sample Data', FileCode2],
                ['documentation', 'Documentation', BookOpenText],
                ['history', 'History', Clock],
              ] as [Tab, string, typeof Table2][]
            ).map(([key, label, Icon]) => (
              <button
                key={key}
                onClick={() => setTab(key)}
                className={`inline-flex items-center gap-2 whitespace-nowrap border-b-2 px-3 py-2 text-sm font-medium ${
                  tab === key ? 'border-emerald-600 text-emerald-700 dark:text-emerald-400' : 'border-transparent text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
                }`}
              >
                <Icon className="h-4 w-4" /> {label}
              </button>
            ))}
          </div>

          {tab === 'schema' && (
            <div className="space-y-3">
              {(securityDetail.data?.open_pii_gaps?.length ?? 0) > 0 && (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3.5 py-2.5 text-xs text-rose-800 dark:border-rose-900/70 dark:bg-rose-950/30 dark:text-rose-200">
                  <div className="flex flex-wrap items-center gap-2">
                    <TriangleAlert className="h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />
                    <span className="font-semibold">
                      PII Masking Gap: {securityDetail.data?.open_pii_gaps?.length} sensitive column{(securityDetail.data?.open_pii_gaps?.length ?? 0) === 1 ? '' : 's'} lack an active Snowflake Masking Policy
                    </span>
                    <span className="font-mono text-[11px]">
                      ({(securityDetail.data?.open_pii_gaps ?? []).map((g) => g.column_name).join(', ')})
                    </span>
                  </div>
                  <button type="button" onClick={() => setTab('security')} className="font-medium underline">
                    View Security Details
                  </button>
                </div>
              )}
              <SchemaTab
                assetType={asset.asset_type}
                semanticView={semanticView}
                totalColumns={columns.length}
                filteredColumns={filteredColumns}
                columnSearch={columnSearch}
                onColumnSearchChange={setColumnSearch}
                columnSort={columnSort}
                onColumnSortChange={setColumnSort}
                columnDescEdits={edits.column_desc}
                expandedDesc={expandedDesc}
                onToggleDesc={handleToggleDesc}
                onChangeDesc={handleChangeColDesc}
                canEdit={canEdit}
                canWrite={canWrite}
                linkedTerms={linkedTerms}
                glossaryAdd={edits.glossary_add}
                allTermsMap={allTermsMap}
                termsForPicker={termsForPicker}
                groups={groups}
                onAssignTag={assignTag}
                onUnassignTag={unassignTag}
                onToggleGlossary={toggleGlossary}
              />
            </div>
          )}

          {tab === 'lineage' && (
            <div className="space-y-4">
              <ImpactCards impact={impact.data} />
              <Suspense fallback={<div className="p-6 text-sm text-slate-500">Loading lineage graph…</div>}>
                <LineageFlowExplorer
                  key={`${id}-${depth}`}
                  graph={detail.data.graph}
                  focusAssetId={asset.id}
                  depth={depth}
                  onDepthChange={setDepth}
                  impact={impact.data ?? null}
                  showImpactCard={false}
                  onOpenAsset={(aid) => {
                    const node = detail.data?.graph?.nodes?.find((n) => n.id === aid)
                    if (node?.asset_key) navigate(`/table/${encodeURIComponent(node.asset_key)}/lineage`)
                  }}
                />
              </Suspense>
            </div>
          )}

          {tab === 'sql' && (
            <Card>
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                <CardTitle className="text-base">SQL</CardTitle>
                <div className="flex items-center gap-2">
                  <div className="inline-flex flex-wrap rounded-full bg-slate-100 p-1 dark:bg-slate-800">
                    {sqlModes.map((m) => (
                      <button
                        key={m.key}
                        type="button"
                        onClick={() => setSqlMode(m.key)}
                        className={`rounded-full px-3 py-1 text-xs font-medium ${initialSqlMode === m.key ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-700 dark:text-slate-100' : 'text-slate-500'}`}
                      >
                        {m.label}
                      </button>
                    ))}
                  </div>
                  {initialSqlMode !== 'sample-queries' && activeSql && (
                    <Button size="sm" variant="outline" onClick={() => copy(activeSql, 'SQL')}>
                      <Copy className="h-3.5 w-3.5" /> Copy SQL
                    </Button>
                  )}
                </div>
              </CardHeader>
              <CardContent>
                {initialSqlMode === 'sample-queries' ? (
                  <SampleQueriesPanel
                    assetId={asset.id}
                    queries={sampleQueries.data?.queries ?? []}
                    isLoading={sampleQueries.isLoading}
                    canWrite={canEdit}
                    onCopy={(text) => copy(text, 'Sample SQL')}
                    onChanged={() => void queryClient.invalidateQueries({ queryKey: ['asset-sample-queries', id] })}
                  />
                ) : activeSql ? (
                  <pre className="max-h-[520px] overflow-auto rounded-lg border border-slate-200 bg-slate-50 p-4 font-mono text-xs leading-relaxed text-slate-700 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-300">{activeSql}</pre>
                ) : asset.is_secure ? (
                  <div className="flex items-start gap-2.5 rounded-lg border border-amber-200 bg-amber-50/70 p-4 text-sm text-amber-900 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-200">
                    <Lock className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
                    <div>
                      <div className="font-medium">DDL is hidden by Snowflake for this Secure View.</div>
                      <p className="mt-0.5 text-xs text-amber-800/90 dark:text-amber-300/90">Lineage is resolved from OBJECT_DEPENDENCIES.</p>
                    </div>
                  </div>
                ) : (
                  <div className="rounded-lg border border-dashed border-slate-300 p-8 text-center text-sm text-slate-500 dark:border-slate-700">
                    No SQL recorded for this asset{asset.asset_type === 'source' || asset.asset_type === 'seed' ? ' (sources and seeds do not carry SQL)' : ''}.
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {tab === 'quality' && (
            <div className="space-y-4">
              {assetDqScore.data?.overall && (
                <Card>
                  <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                    <CardTitle className="flex items-center gap-2 text-sm font-semibold">
                      <BarChart3 className="h-4 w-4 text-emerald-600" /> Current Data Quality Score (DQ_CURRENT_SCORE)
                    </CardTitle>
                    <div className="flex items-center gap-1.5">
                      <Badge variant="palette" className={sourceOriginBadgeClass(assetDqScore.data.overall.source_system)}>
                        {assetDqScore.data.overall.source_system === 'dbt' ? 'dbt' : assetDqScore.data.overall.source_system === 'manual' ? 'Manual' : 'Snowflake DQ'}
                      </Badge>
                      <Badge variant="palette" className={qualityStatusBadgeClass(assetDqScore.data.overall.status)}>
                        {assetDqScore.data.overall.status}
                      </Badge>
                    </div>
                  </CardHeader>
                  <CardContent className="space-y-3 pt-1">
                    <div className="flex flex-wrap items-baseline gap-4">
                      <div className="text-2xl font-bold tabular-nums">
                        {assetDqScore.data.overall.score_pct != null ? `${assetDqScore.data.overall.score_pct.toFixed(1)}%` : '—'}
                      </div>
                      <div className="text-xs text-slate-500">
                        {assetDqScore.data.overall.tests_passed} passed · {assetDqScore.data.overall.tests_failed} failed · {assetDqScore.data.overall.tests_warned} warned · {assetDqScore.data.overall.tests_error} error · {assetDqScore.data.overall.tests_not_run + assetDqScore.data.overall.tests_skipped} not run/skipped
                      </div>
                      <div className="ml-auto text-[11px] text-slate-400">
                        Computed {formatDateTime(assetDqScore.data.overall.computed_at)}
                      </div>
                    </div>
                    {assetDqScore.data.by_dimension.length > 0 && (
                      <div className="flex flex-wrap gap-2 border-t border-slate-100 pt-2.5 dark:border-slate-800">
                        {assetDqScore.data.by_dimension.map((d) => (
                          <div
                            key={`${d.dimension}-${d.source_system}`}
                            className="inline-flex items-center gap-1.5 rounded-full border border-slate-200 bg-slate-50 px-2.5 py-1 text-xs dark:border-slate-700 dark:bg-slate-900"
                          >
                            <span className="font-medium capitalize">{d.dimension}</span>
                            <span className="font-mono font-semibold tabular-nums">
                              {d.score_pct != null ? `${d.score_pct.toFixed(1)}%` : '—'}
                            </span>
                            <Badge variant="palette" className={`${qualityStatusBadgeClass(d.status)} !px-1.5 !py-0 !text-[10px]`}>
                              {d.status}
                            </Badge>
                          </div>
                        ))}
                      </div>
                    )}
                  </CardContent>
                </Card>
              )}
              <Suspense fallback={<div className="p-6 text-sm text-slate-500">Loading quality assertions…</div>}>
                <QualityExplorer
                  fqn={asset.fqn || asset.asset_key}
                  assetId={asset.id}
                  extraHeader={
                    <div className="flex flex-wrap items-center gap-2 text-xs text-slate-500">
                      <span>Attached dbt tests and manual assertions for this asset.</span>
                      {qualitySummary.data && (
                        <span className="ml-auto rounded-full bg-slate-100 px-2 py-0.5 dark:bg-slate-800">
                          {qualitySummary.data.pass}/{qualitySummary.data.total} passing
                        </span>
                      )}
                    </div>
                  }
                />
              </Suspense>
            </div>
          )}

          {tab === 'profile' && <ProfileTab profile={profile} dbtMeta={dbtMeta} />}

          {tab === 'properties' && <PropertiesTab asset={asset} dbtMeta={dbtMeta} />}

          {tab === 'security' && <SecurityTab security={securityDetail} />}

          {tab === 'sample-data' && <SampleDataTab sampleData={sampleData} />}

          {tab === 'history' && <HistoryTab assetId={asset.id} />}

          {tab === 'documentation' && (
            <DocumentationTab
              targetType="asset"
              targetId={asset.id}
              domainId={asset.domain_id}
              knownAssets={(detail.data?.graph?.nodes ?? [])
                .filter((n) => Boolean(n.name && n.asset_key))
                .map((n) => ({ name: n.name, fqn: n.asset_key }))}
            />
          )}
        </div>

        <aside className="w-full space-y-4 xl:w-80 xl:shrink-0">
          <Card>
            <CardHeader className="pb-2"><CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">Tags {pendingBadge('asset_metadata_edit')}</CardTitle></CardHeader>
            <CardContent className="space-y-2">
              {assetTagItems.length === 0 && <p className="text-xs text-slate-500">No tags assigned.</p>}
              <div className="flex flex-wrap items-center gap-1.5">
                {assetTagItems.map((t) => (
                  <TagChip key={`${t.fqn}-${t.source}`} tag={t} onRemove={canEdit ? () => unassignTag(null, t) : undefined} />
                ))}
              </div>
              {canEdit && (
                <MultiTagPicker
                  groups={groups}
                  assignedFqns={assetAssignedFqns}
                  canManage={canWrite}
                  onAssign={(tag) => assignTag(null, { id: tag.id, mutually_exclusive: tag.mutually_exclusive })}
                  onToggle={(tag) => {
                    const active = assetTagItems.find((t) => t.fqn === tag.fqn)
                    if (active) unassignTag(null, active)
                  }}
                  trigger={
                    <button type="button" className="inline-flex h-7 items-center gap-1 rounded-full border border-dashed border-slate-300 px-2.5 text-[11px] font-medium text-slate-500 hover:border-emerald-400 hover:text-emerald-700 dark:border-slate-700 dark:text-slate-400">
                      + Tag
                    </button>
                  }
                />
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader className="pb-2"><CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">Glossary Terms</CardTitle></CardHeader>
            <CardContent className="space-y-2">
              {assetTermsLinked.length === 0 && <p className="text-xs text-slate-500">No asset-level glossary terms linked.</p>}
              <div className="flex flex-wrap items-center gap-1.5">
                {assetTermsLinked.map((t) => (
                  <GlossaryChip key={t.link_id} term={t} onRemove={canEdit ? () => toggleGlossary(t.term_id, '') : undefined} />
                ))}
              </div>
              {edits.glossary_add.filter((g) => !g.column_name).map((g) => {
                const term = allTermsMap.get(g.term_id)
                return (
                  <div key={`gadd-${g.term_id}`} className="flex items-center gap-2 rounded-md border border-dashed border-emerald-400 p-1.5 text-xs">
                    <span className="font-medium">{term?.name ?? g.term_id}</span>
                    <span className="ml-auto text-emerald-600">pending</span>
                  </div>
                )
              })}
              {canEdit && (
                <GlossaryTermPicker
                  terms={termsForPicker}
                  linkedIds={new Set([...assetTermsLinked.map((t) => t.term_id), ...edits.glossary_add.filter((g) => !g.column_name).map((g) => g.term_id)])}
                  onPick={(tid) => toggleGlossary(tid, '')}
                  onUnpick={(tid) => toggleGlossary(tid, '')}
                  trigger={
                    <button type="button" className="inline-flex h-7 items-center gap-1 rounded-full border border-dashed border-indigo-300 px-2.5 text-[11px] font-medium text-indigo-600 hover:border-indigo-400 hover:bg-indigo-50 dark:border-indigo-700 dark:text-indigo-300 dark:hover:bg-indigo-950/40">
                      + Term
                    </button>
                  }
                />
              )}
              <p className="text-[11px] text-slate-400">Column-level terms are edited inline in the Schema table.</p>
            </CardContent>
          </Card>

          {assetSuggestions.data?.vector_ready &&
            (assetSuggestions.data.glossary_terms.length > 0 || assetSuggestions.data.tags.length > 0) && (
              <Card>
                <CardHeader className="pb-2">
                  <CardTitle className="flex items-center gap-1.5 text-sm font-semibold text-slate-600 dark:text-slate-300">
                    <Sparkles className="h-3.5 w-3.5 text-emerald-600" />
                    Suggested Glossary &amp; Tags
                  </CardTitle>
                </CardHeader>
                <CardContent className="space-y-3">
                  {assetSuggestions.data.tags.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="text-[11px] font-medium text-slate-500">Suggested tags</div>
                      <div className="flex flex-wrap gap-1.5">
                        {assetSuggestions.data.tags.map((st) => (
                          <button
                            key={st.id}
                            type="button"
                            disabled={!canEdit || tagMutation.isPending}
                            onClick={() => assignTag(null, { id: st.id, mutually_exclusive: false })}
                            title={`${st.fqn} (${Math.round(st.similarity_score * 100)}% match)${st.description ? ` — ${st.description}` : ''}`}
                            className="inline-flex items-center gap-1 rounded-full border border-dashed border-emerald-300 bg-emerald-50/50 px-2 py-0.5 text-[11px] font-medium text-emerald-800 transition-colors hover:border-emerald-500 hover:bg-emerald-50 disabled:cursor-default disabled:opacity-60 dark:border-emerald-800 dark:bg-emerald-950/30 dark:text-emerald-300"
                          >
                            {canEdit && <Plus className="h-2.5 w-2.5" />}
                            <span>{st.name}</span>
                            <span className="text-[10px] opacity-70">{Math.round(st.similarity_score * 100)}%</span>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
                  {assetSuggestions.data.glossary_terms.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="text-[11px] font-medium text-slate-500">Suggested glossary terms</div>
                      <div className="flex flex-wrap gap-1.5">
                        {assetSuggestions.data.glossary_terms.map((gt) => {
                          const alreadyQueued = edits.glossary_add.some((g) => !g.column_name && g.term_id === gt.id)
                          return (
                            <button
                              key={gt.id}
                              type="button"
                              disabled={!canEdit || alreadyQueued}
                              onClick={() => toggleGlossary(gt.id, '')}
                              title={`${gt.definition} (${Math.round(gt.similarity_score * 100)}% match)`}
                              className="inline-flex items-center gap-1 rounded-full border border-dashed border-indigo-300 bg-indigo-50/50 px-2 py-0.5 text-[11px] font-medium text-indigo-800 transition-colors hover:border-indigo-500 hover:bg-indigo-50 disabled:cursor-default disabled:opacity-60 dark:border-indigo-800 dark:bg-indigo-950/30 dark:text-indigo-300"
                            >
                              {canEdit && !alreadyQueued && <Plus className="h-2.5 w-2.5" />}
                              <span>{gt.name}</span>
                              <span className="text-[10px] opacity-70">
                                {alreadyQueued ? 'queued' : `${Math.round(gt.similarity_score * 100)}%`}
                              </span>
                            </button>
                          )
                        })}
                      </div>
                    </div>
                  )}
                </CardContent>
              </Card>
            )}

          {similarAssets.data?.vector_ready && similarAssets.data.items.length > 0 && (
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="flex items-center gap-1.5 text-sm font-semibold text-slate-600 dark:text-slate-300">
                  <Sparkles className="h-3.5 w-3.5 text-emerald-600" />
                  Similar Assets
                </CardTitle>
              </CardHeader>
              <CardContent className="space-y-2">
                {similarAssets.data.items.map((sa) => (
                  <Link
                    key={sa.id}
                    to={`/table/${encodeURIComponent(sa.fqn || sa.asset_key)}/schema`}
                    className="block rounded-lg border border-slate-200/80 p-2 transition-colors hover:border-emerald-400 hover:bg-slate-50 dark:border-slate-800 dark:hover:border-emerald-700 dark:hover:bg-slate-800/40"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="inline-flex min-w-0 items-center gap-1.5 text-xs font-semibold text-emerald-700 dark:text-emerald-400">
                        <PlatformIcon platform={sa.platform} className="h-3 w-3 shrink-0" />
                        <span className="truncate">{sa.name}</span>
                      </span>
                      <span className="shrink-0 rounded-full bg-emerald-50 px-1.5 py-0.5 text-[10px] font-semibold tabular-nums text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300">
                        {Math.round(sa.similarity_score * 100)}%
                      </span>
                    </div>
                    <div className="mt-0.5 truncate font-mono text-[10px] text-slate-400">{sa.asset_key}</div>
                    {sa.domain_slug && (
                      <div className="mt-1">
                        <Badge variant="palette" className={`${domainBadgeClass(sa.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>
                          {sa.domain_name || sa.domain_slug}
                        </Badge>
                      </div>
                    )}
                  </Link>
                ))}
              </CardContent>
            </Card>
          )}

          {!canEdit && <p className="text-xs text-slate-500">Your role has read-only access to this asset.</p>}
        </aside>
      </div>

      {dirty && (
        <div className="sticky bottom-0 z-30 -mx-4 border-t border-slate-200 bg-white/90 px-4 py-3 shadow-[0_-4px_12px_rgba(0,0,0,0.06)] backdrop-blur md:-mx-6 md:px-6 dark:border-slate-700 dark:bg-slate-900/90">
          <div className="flex flex-wrap items-center gap-3">
            <span className="text-sm font-medium">{dirtyCount} unsaved change{dirtyCount === 1 ? '' : 's'}</span>
            {saveError && <span className="text-xs text-red-600">{saveError}</span>}
            <div className="ml-auto flex gap-2">
              <Button variant="outline" disabled={save.isPending} onClick={() => { setEdits(emptyEdits); setSaveError(null) }}>Discard</Button>
              <Button disabled={save.isPending} onClick={() => save.mutate()}>
                {save.isPending ? 'Saving…' : canDirect ? 'Save Changes' : 'Submit for Approval'}
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

function ImpactCards({ impact }: { impact?: ImpactSummary | null }) {
  if (!impact) return null
  return (
    <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
      <div className="rounded-lg border border-slate-200 bg-white p-3 dark:border-slate-800 dark:bg-slate-900">
        <div className="text-[11px] text-slate-500">Downstream assets</div>
        <div className="mt-0.5 text-xl font-bold tabular-nums">{impact.total_downstream_assets}</div>
      </div>
      <div className={`rounded-lg border p-3 ${impact.pii_impacted_count > 0 ? 'border-rose-200 bg-rose-50 dark:border-rose-900 dark:bg-rose-950/40' : 'border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900'}`}>
        <div className="text-[11px] text-slate-500">PII impacted</div>
        <div className="mt-0.5 text-xl font-bold tabular-nums">{impact.pii_impacted_count}</div>
      </div>
      <div className={`rounded-lg border p-3 ${impact.verified_impacted_count > 0 ? 'border-amber-200 bg-amber-50 dark:border-amber-900 dark:bg-amber-950/40' : 'border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900'}`}>
        <div className="text-[11px] text-slate-500">Verified impacted</div>
        <div className="mt-0.5 text-xl font-bold tabular-nums">{impact.verified_impacted_count}</div>
      </div>
      <div className="rounded-lg border border-slate-200 bg-white p-3 dark:border-slate-800 dark:bg-slate-900">
        <div className="text-[11px] text-slate-500">Max depth</div>
        <div className="mt-0.5 text-xl font-bold tabular-nums">{impact.max_depth}</div>
      </div>
    </div>
  )
}

function DetailSkeleton() {
  return (
    <div className="animate-pulse space-y-4">
      <div className="h-3 w-48 rounded bg-slate-200 dark:bg-slate-800" />
      <div className="h-36 rounded-xl bg-slate-100 dark:bg-slate-800/60" />
      <div className="grid gap-4 lg:grid-cols-3">
        <div className="h-64 rounded-xl bg-slate-100 lg:col-span-2 dark:bg-slate-800/60" />
        <div className="h-64 rounded-xl bg-slate-100 dark:bg-slate-800/60" />
      </div>
    </div>
  )
}
