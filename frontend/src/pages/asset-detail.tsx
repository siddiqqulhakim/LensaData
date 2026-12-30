import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from 'react-router-dom'
import {
  ArrowLeft,
  BarChart3,
  CheckCircle2,
  ChevronRight,
  Clock,
  Copy,
  Database,
  EyeOff,
  FileCode2,
  GitBranch,
  Layers,
  Lock,
  Pencil,
  Plus,
  Search,
  Shield,
  Table2,
  Trash2,
  TriangleAlert,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { formatBytes, formatCompactNumber } from '@/components/quality-explorer'
import { PlatformIcon } from '@/components/platform-icon'
import type { AssetEditRequest, AssetSampleData, AssetSampleQuery, AssetSecurityDetail, ImpactSummary, SemanticViewMetadata, TagItem } from '@/api/client'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { GlossaryChip, GlossaryTermPicker, MultiTagPicker, SearchableCombobox, SelectMenu, TagChip } from '@/components/ui/pickers'
import LineageFlowExplorer from '@/components/lineage-flow'
import QualityExplorer from '@/components/quality-explorer'
import { useAuth, useHasPermissionAnywhere, hasRoleBinding } from '@/hooks/auth'
import { useToast } from '@/components/toast'
import {
  approvalStatusBadgeClass,
  certificationBadgeClass,
  domainBadgeClass,
  maskedBadgeClass,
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

type Tab = 'schema' | 'quality' | 'profile' | 'properties' | 'sql' | 'lineage' | 'security' | 'sample-data'
const TAB_KEYS: Tab[] = ['schema', 'quality', 'profile', 'properties', 'sql', 'lineage', 'security', 'sample-data']

type Edits = {
  description?: string
  tier?: string
  certification_status?: string
  owner_user_id?: string
  steward_user_id?: string
  column_desc: Record<string, string>
  glossary_add: { term_id: string; column_name: string }[]
  glossary_remove: string[]
}

const emptyEdits: Edits = {
  column_desc: {},
  glossary_add: [],
  glossary_remove: [],
}

function cloneEdits(e: Edits): Edits {
  return JSON.parse(JSON.stringify(e)) as Edits
}

type DbtMeta = {
  dbt?: {
    compiled_code?: string
    raw_code?: string
    config?: Record<string, unknown>
    project?: Record<string, unknown>
    catalog_stats?: Record<string, unknown>
    catalog_comment?: string
    original_file_path?: string
    patch_path?: string
    relation_name?: string
    fqn?: string[]
    checksum?: unknown
    refs?: unknown[]
    sources?: unknown[]
    meta?: Record<string, unknown>
    uid?: string
  }
  [key: string]: unknown
}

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

function tagIdOf(t: TagItem): string {
  return t.tag_id || t.id
}

export default function AssetDetailPage() {
  const params = useParams<{ fqn: string; tab?: string }>()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { me } = useAuth()
  const toast = useToast()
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
  const impact = useQuery({
    queryKey: ['asset-impact', id, depth],
    queryFn: () => api.assetImpact(id!, depth),
    enabled: Boolean(id) && tab === 'lineage',
    retry: false,
  })
  const governanceUsers = useQuery({ queryKey: ['governance-users'], queryFn: api.governanceUsers, enabled: canWrite, retry: false })
  const tagGroups = useQuery({ queryKey: ['tag-groups'], queryFn: api.tagGroups, enabled: Boolean(id), retry: false })
  const qualitySummary = useQuery({ queryKey: ['asset-quality-summary', id], queryFn: () => api.assetQualitySummary(id!), enabled: Boolean(id), retry: false })
  const assetDqScore = useQuery({ queryKey: ['asset-dq-score', id], queryFn: () => api.assetDqScore(id!), enabled: Boolean(id), retry: false })
  const allApprovals = useQuery({ queryKey: ['approvals-for-asset', id], queryFn: () => api.approvals({ limit: 100 }), retry: false })
  const glossaryTerms = useQuery({ queryKey: ['glossary-terms-picker'], queryFn: () => api.glossaryTerms({ limit: 100 }), enabled: Boolean(id), retry: false })
  const profile = useQuery({ queryKey: ['asset-profile', id], queryFn: () => api.assetProfile(id!), enabled: Boolean(id) && tab === 'profile', retry: false })
  const securityDetail = useQuery({ queryKey: ['asset-security', id], queryFn: () => api.assetSecurity(id!), enabled: Boolean(id) && tab === 'security', retry: false })
  const sampleData = useQuery({ queryKey: ['asset-sample-data', id], queryFn: () => api.assetSampleData(id!), enabled: Boolean(id) && tab === 'sample-data', retry: false })
  const sampleQueries = useQuery({ queryKey: ['asset-sample-queries', id], queryFn: () => api.assetSampleQueries(id!), enabled: Boolean(id) && tab === 'sql', retry: false })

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

  const patch = (mut: (e: Edits) => void) => {
    setEdits((prev) => {
      const next = cloneEdits(prev)
      mut(next)
      return next
    })
  }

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

  const { asset, columns, glossary_terms: assetTerms, asset_tags: assetTagItems, security, semantic_view: semanticView } = detail.data
  const assetDomainSlug = asset.domain_slug ?? null
  const domainLabel = asset.domain_name || asset.domain_slug || ''
  const isAdminGlobal = hasRoleBinding(me, ['admin'])
  const isDomainOwner = hasRoleBinding(me, ['data_owner'], assetDomainSlug)
  const canEdit =
    canWrite &&
    hasRoleBinding(me, ['admin', 'data_owner', 'data_steward', 'data_engineer', 'custodian'], assetDomainSlug) &&
    (isAdminGlobal || (me?.role_bindings.some((b) => !b.domain_id || b.domain_slug === assetDomainSlug) ?? false))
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

  const linkedTerms = assetTerms.filter((t) => !edits.glossary_remove.includes(t.link_id))
  const assetTermsLinked = linkedTerms.filter((t) => !t.column_name)
  const columnTerms = (col: string) => linkedTerms.filter((t) => t.column_name === col)
  const pendingColTerms = (col: string) => edits.glossary_add.filter((g) => g.column_name === col)

  const toggleGlossary = (termId: string, columnName: string) => {
    const existing = assetTerms.find((t) => t.term_id === termId && (t.column_name || '') === columnName)
    if (existing && edits.glossary_remove.includes(existing.link_id)) {
      patch((x) => { x.glossary_remove = x.glossary_remove.filter((lid) => lid !== existing.link_id) })
      return
    }
    if (existing) {
      patch((x) => { if (!x.glossary_remove.includes(existing.link_id)) x.glossary_remove.push(existing.link_id) })
      return
    }
    patch((x) => {
      if (!x.glossary_add.some((g) => g.term_id === termId && g.column_name === columnName)) {
        x.glossary_add.push({ term_id: termId, column_name: columnName })
      }
    })
  }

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
  const copy = (text: string, what: string) => {
    void navigator.clipboard?.writeText(text).then(() => toast.success(`${what} copied`)).catch(() => toast.error('Copy failed'))
  }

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
  const groups = tagGroups.data?.groups ?? []
  const assetAssignedFqns = new Set((assetTagItems ?? []).map((t) => t.fqn))
  const termsForPicker = (glossaryTerms.data?.terms ?? []).map((t) => ({ id: t.id, name: t.name, status: t.status, slug: t.slug }))

  const assignTag = (columnName: string | null, tag: { id: string; mutually_exclusive: boolean }) => {
    tagMutation.mutate({ type: 'assign', tagId: tag.id, columnName: columnName ?? undefined, replace: tag.mutually_exclusive })
  }
  const unassignTag = (columnName: string | null, tag: TagItem) => {
    tagMutation.mutate({ type: 'unassign', tagId: tagIdOf(tag), columnName: columnName ?? undefined })
  }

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
            <div className="space-y-4">
              {asset.asset_type === 'semantic_view' && semanticView && (
                <SemanticViewPanel semanticView={semanticView} />
              )}
              <Card>
              <CardContent className="p-0">
                <div className="flex flex-col gap-3 border-b border-slate-100 p-3 sm:flex-row sm:items-center dark:border-slate-800">
                  <div className="relative min-w-[200px] flex-1">
                    <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
                    <Input value={columnSearch} onChange={(e) => setColumnSearch(e.target.value)} placeholder="Search columns…" className="h-10 pl-9 text-sm" />
                  </div>
                  <SelectMenu
                    value={columnSort}
                    onValueChange={(v) => setColumnSort(v as 'ordinal' | 'name' | 'type')}
                    ariaLabel="Sort columns"
                    size="md"
                    className="w-[160px]"
                    options={[
                      { value: 'ordinal', label: 'Sort: Ordinal' },
                      { value: 'name', label: 'Sort: Name' },
                      { value: 'type', label: 'Sort: Type' },
                    ]}
                  />
                </div>
                <div className="overflow-x-auto">
                  <table className="w-full text-sm">
                    <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                      <tr>
                        <th className="px-4 py-2.5 font-medium">#</th>
                        <th className="px-4 py-2.5 font-medium">Column</th>
                        <th className="px-4 py-2.5 font-medium">Type</th>
                        <th className="px-4 py-2.5 font-medium">Description</th>
                        <th className="px-4 py-2.5 font-medium">Tags</th>
                        <th className="px-4 py-2.5 font-medium">Glossary Terms</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredColumns.length === 0 && (
                        <tr><td colSpan={6} className="px-4 py-8 text-center text-slate-500">{columns.length === 0 ? 'No columns recorded.' : 'No columns match your search.'}</td></tr>
                      )}
                      {filteredColumns.map((c) => {
                        const descVal = edits.column_desc[c.name] ?? c.description
                        const fullDesc = c.description ?? ''
                        const isLong = fullDesc.length > 180
                        const descExpanded = Boolean(expandedDesc[c.name])
                        const colTerms = columnTerms(c.name)
                        const pendingTerms = pendingColTerms(c.name)
                        const colTagItems: TagItem[] = (c.tags ?? []) as TagItem[]
                        const colAssignedFqns = new Set(colTagItems.map((t) => t.fqn))
                        const colLinkedIds = new Set([
                          ...colTerms.map((t) => t.term_id),
                          ...pendingTerms.map((g) => g.term_id),
                        ])
                        return (
                          <tr key={c.id} className="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/70">
                            <td className="px-4 py-2 text-slate-400">{c.ordinal_position ?? '—'}</td>
                            <td className="px-4 py-2 font-mono text-xs">
                              <span className="inline-flex items-center gap-1">
                                <span>{c.name}</span>
                                {c.is_primary_key && (
                                  <span title="Primary key" className="rounded border border-amber-300 bg-amber-50 px-1 py-0.5 text-[9px] font-semibold uppercase leading-none text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">PK</span>
                                )}
                                {c.is_foreign_key && (
                                  <span
                                    title={c.foreign_key_ref ? `References ${c.foreign_key_ref.database}.${c.foreign_key_ref.schema}.${c.foreign_key_ref.table}.${c.foreign_key_ref.column}` : 'Foreign key'}
                                    className="rounded border border-violet-300 bg-violet-50 px-1 py-0.5 text-[9px] font-semibold uppercase leading-none text-violet-800 dark:border-violet-800 dark:bg-violet-950/40 dark:text-violet-300"
                                  >FK</span>
                                )}
                                {c.is_masked && (
                                  <span
                                    title={c.masking_policies && c.masking_policies.length > 0 ? `Masked by ${c.masking_policies.join(', ')}` : 'Masked by Snowflake Masking Policy'}
                                    className={`inline-flex items-center gap-0.5 rounded border px-1 py-0.5 text-[9px] font-semibold uppercase leading-none ${maskedBadgeClass}`}
                                  >
                                    <EyeOff className="h-2.5 w-2.5" /> Masked
                                  </span>
                                )}
                              </span>
                            </td>
                            <td className="px-4 py-2 font-mono text-xs text-slate-500">{c.data_type || '—'}</td>
                            <td className="px-4 py-2">
                              {canEdit ? (
                                <>
                                  <textarea
                                    value={descVal}
                                    onChange={(e) => patch((x) => { x.column_desc[c.name] = e.target.value })}
                                    rows={descExpanded ? 6 : 2}
                                    placeholder="Add description…"
                                    className="w-full min-w-[180px] rounded border border-transparent bg-transparent px-1 py-0.5 text-xs hover:border-slate-200 focus:border-slate-300 focus:bg-white focus:outline-none dark:text-slate-300 dark:hover:border-slate-700 dark:focus:bg-slate-900"
                                  />
                                  {isLong && (
                                    <button
                                      type="button"
                                      onClick={() => setExpandedDesc((m) => ({ ...m, [c.name]: !descExpanded }))}
                                      className="mt-0.5 text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                                    >
                                      {descExpanded ? 'Show less' : 'Show more'}
                                    </button>
                                  )}
                                </>
                              ) : (
                                <>
                                  <span className={cn('block whitespace-pre-wrap text-slate-600 dark:text-slate-300', !descExpanded && 'line-clamp-3')}>
                                    {c.description || '—'}
                                  </span>
                                  {isLong && (
                                    <button
                                      type="button"
                                      onClick={() => setExpandedDesc((m) => ({ ...m, [c.name]: !descExpanded }))}
                                      className="mt-0.5 text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                                    >
                                      {descExpanded ? 'Show less' : 'Show more'}
                                    </button>
                                  )}
                                </>
                              )}
                            </td>
                            <td className="px-4 py-2">
                              <div className="flex flex-wrap items-center gap-1">
                                {colTagItems.slice(0, 3).map((t) => (
                                  <TagChip key={`${t.fqn}-${t.source}`} tag={t} onRemove={canEdit ? () => unassignTag(c.name, t) : undefined} />
                                ))}
                                {colTagItems.length > 3 && (
                                  <MultiTagPicker
                                    groups={groups}
                                    assignedFqns={colAssignedFqns}
                                    canManage={canWrite}
                                    onAssign={(tag) => assignTag(c.name, { id: tag.id, mutually_exclusive: tag.mutually_exclusive })}
                                    onToggle={(tag) => {
                                      const active = colTagItems.find((t) => t.fqn === tag.fqn)
                                      if (active) unassignTag(c.name, active)
                                    }}
                                    trigger={
                                      <button type="button" className="rounded-full border border-slate-200 px-1.5 py-0.5 text-[10px] font-medium text-slate-500 hover:border-slate-300 dark:border-slate-700">
                                        +{colTagItems.length - 3} more
                                      </button>
                                    }
                                  />
                                )}
                                {canEdit && (
                                  <MultiTagPicker
                                    groups={groups}
                                    assignedFqns={colAssignedFqns}
                                    canManage={canWrite}
                                    onAssign={(tag) => assignTag(c.name, { id: tag.id, mutually_exclusive: tag.mutually_exclusive })}
                                    onToggle={(tag) => {
                                      const active = colTagItems.find((t) => t.fqn === tag.fqn)
                                      if (active) unassignTag(c.name, active)
                                    }}
                                    trigger={
                                      <button type="button" className="inline-flex h-6 items-center rounded-full border border-dashed border-slate-300 px-2 text-[10px] font-medium text-slate-500 hover:border-emerald-400 hover:text-emerald-700 dark:border-slate-700 dark:text-slate-400">
                                        + Tag
                                      </button>
                                    }
                                  />
                                )}
                              </div>
                            </td>
                            <td className="px-4 py-2">
                              <div className="flex flex-wrap items-center gap-1">
                                {colTerms.slice(0, 3).map((t) => (
                                  <GlossaryChip key={t.link_id} term={t} onRemove={canEdit ? () => toggleGlossary(t.term_id, c.name) : undefined} />
                                ))}
                                {colTerms.length > 3 && (
                                  <GlossaryTermPicker
                                    terms={termsForPicker}
                                    linkedIds={colLinkedIds}
                                    onPick={(tid) => toggleGlossary(tid, c.name)}
                                    onUnpick={(tid) => toggleGlossary(tid, c.name)}
                                    trigger={
                                      <button type="button" className="rounded-full border border-slate-200 px-1.5 py-0.5 text-[10px] font-medium text-slate-500 hover:border-slate-300 dark:border-slate-700">
                                        +{colTerms.length - 3} more
                                      </button>
                                    }
                                  />
                                )}
                                {pendingTerms.map((g) => {
                                  const term = glossaryTerms.data?.terms.find((t) => t.id === g.term_id)
                                  return <span key={`gt-${g.term_id}`} className="rounded-full border border-dashed border-emerald-400 px-1.5 py-0.5 text-[10px] text-emerald-700 dark:text-emerald-400">+ {term?.name ?? g.term_id}</span>
                                })}
                                {canEdit && (
                                  <GlossaryTermPicker
                                    terms={termsForPicker}
                                    linkedIds={colLinkedIds}
                                    onPick={(tid) => toggleGlossary(tid, c.name)}
                                    onUnpick={(tid) => toggleGlossary(tid, c.name)}
                                  />
                                )}
                              </div>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              </CardContent>
            </Card>
            </div>
          )}

          {tab === 'lineage' && (
            <div className="space-y-4">
              <ImpactCards impact={impact.data} />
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
            </div>
          )}

          {tab === 'profile' && <ProfileTab profile={profile} dbtMeta={dbtMeta} />}

          {tab === 'properties' && <PropertiesTab asset={asset} dbtMeta={dbtMeta} />}

          {tab === 'security' && <SecurityTab security={securityDetail} />}

          {tab === 'sample-data' && <SampleDataTab sampleData={sampleData} />}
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
                const term = glossaryTerms.data?.terms.find((x) => x.id === g.term_id)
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

function propEntries(obj: Record<string, unknown> | undefined): Array<[string, unknown]> {
  if (!obj) return []
  return Object.entries(obj).filter(([, v]) => v !== null && v !== undefined && v !== '' && !(Array.isArray(v) && v.length === 0) && !(typeof v === 'object' && !Array.isArray(v) && Object.keys(v as object).length === 0))
}

function PropGroup({ title, entries }: { title: string; entries: Array<[string, unknown]> }) {
  if (entries.length === 0) return null
  return (
    <Card>
      <CardHeader className="pb-2"><CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">{title}</CardTitle></CardHeader>
      <CardContent className="grid grid-cols-1 gap-x-6 gap-y-2.5 sm:grid-cols-2 lg:grid-cols-3">
        {entries.map(([k, v]) => (
          <div key={k} className="min-w-0">
            <div className="text-[11px] uppercase tracking-wide text-slate-400">{k}</div>
            <div className="break-words text-xs text-slate-700 dark:text-slate-300">
              {typeof v === 'object' ? <code className="break-all font-mono">{JSON.stringify(v)}</code> : String(v)}
            </div>
          </div>
        ))}
      </CardContent>
    </Card>
  )
}

function PropertiesTab({
  asset,
  dbtMeta,
}: {
  asset: { platform: string; database_name?: string; schema_name?: string; name: string; materialization?: string | null; meta?: Record<string, unknown>; latest_run_status?: string | null; latest_run_at?: string | null; latest_run_duration_ms?: number | null; dbt_unique_id?: string | null; package_name?: string | null; description?: string; tags?: string[]; asset_type: string }
  dbtMeta: DbtMeta
}) {
  const dbt = dbtMeta.dbt ?? {}
  const customMeta: Array<[string, unknown]> = []
  const customKeys = ['data_product', 'data_domain', 'data_owner', 'source_system', 'dq_filter']
  const rawMeta = (typeof dbt.meta === 'object' && dbt.meta ? dbt.meta : typeof dbtMeta.raw_meta === 'object' && dbtMeta.raw_meta ? (dbtMeta.raw_meta as Record<string, unknown>) : {}) as Record<string, unknown>
  for (const k of customKeys) {
    if (rawMeta[k] !== undefined && rawMeta[k] !== null && rawMeta[k] !== '') customMeta.push([k, rawMeta[k]])
  }
  for (const [k, v] of propEntries(rawMeta)) {
    if (!customKeys.includes(k)) customMeta.push([k, v])
  }
  const configEntries = propEntries(dbt.config)
  const fileEntries: Array<[string, unknown]> = []
  for (const key of ['original_file_path', 'patch_path', 'relation_name', 'fqn', 'checksum', 'refs', 'sources', 'uid'] as const) {
    if (dbt[key] !== undefined && dbt[key] !== null && dbt[key] !== '' && !(Array.isArray(dbt[key]) && (dbt[key] as unknown[]).length === 0)) {
      fileEntries.push([key, dbt[key]])
    }
  }
  const projectEntries = propEntries(dbt.project)
  const coreEntries: Array<[string, unknown]> = (
    [
      ['asset_type', asset.asset_type],
      ['platform', asset.platform],
      ['database', asset.database_name ?? ''],
      ['schema', asset.schema_name ?? ''],
      ['name', asset.name],
      ['materialization', asset.materialization ?? ''],
      ['dbt_unique_id', asset.dbt_unique_id ?? ''],
      ['package_name', asset.package_name ?? ''],
      ['latest_run_status', asset.latest_run_status ?? ''],
      ['latest_run_at', asset.latest_run_at ? formatDateTime(asset.latest_run_at) : ''],
      ['latest_run_duration_ms', asset.latest_run_duration_ms ?? ''],
    ] as Array<[string, unknown]>
  ).filter(([, v]) => v !== '' && v !== null && v !== undefined)

  return (
    <div className="space-y-4">
      <PropGroup title="Model" entries={coreEntries} />
      <PropGroup title="dbt config" entries={configEntries} />
      <PropGroup title="Custom meta (data product, domain, owner, source system, dq filter)" entries={customMeta} />
      <PropGroup title="File & project info" entries={[...fileEntries, ...projectEntries]} />
    </div>
  )
}

function statValue(stats: Record<string, unknown> | undefined, key: string): unknown {
  if (!stats) return undefined
  const entry = stats[key]
  if (entry && typeof entry === 'object' && 'value' in (entry as Record<string, unknown>)) {
    return (entry as Record<string, unknown>).value
  }
  return entry
}

function ProfileTab({
  profile,
  dbtMeta,
}: {
  profile: {
    isLoading: boolean
    data?: {
      has_profile: boolean
      has_stats?: boolean
      row_count?: number | null
      size_bytes?: number | null
      profiled_at?: string | null
      last_modified?: string | null
      column_stats?: Record<string, unknown>
      catalog_stats?: Record<string, unknown>
      columns?: Array<{ name?: string; data_type?: string; ordinal_position?: number; description?: string }>
    }
  }
  dbtMeta: DbtMeta
}) {
  const [rawOpen, setRawOpen] = useState(false)
  if (profile.isLoading) return <Card><CardContent className="p-6 text-sm text-slate-500">Loading profile…</CardContent></Card>
  const data = profile.data
  if (!data || (!data.has_profile && !data.has_stats && !(data.columns && data.columns.length > 0))) {
    return (
      <Card>
        <CardContent className="rounded-lg p-8 text-center">
          <p className="text-sm font-medium text-slate-600 dark:text-slate-300">No profiling data yet</p>
          <p className="mt-1 text-xs text-slate-500">Row counts, sizes, and column metadata appear after ingesting a dbt catalog.json or a warehouse profile.</p>
        </CardContent>
      </Card>
    )
  }
  const stats = data.catalog_stats ?? (dbtMeta.dbt?.catalog_stats as Record<string, unknown> | undefined)
  const rowCount = data.row_count ?? (typeof statValue(stats, 'row_count') === 'number' ? (statValue(stats, 'row_count') as number) : null)
  const sizeBytes = data.size_bytes ?? (typeof statValue(stats, 'bytes') === 'number' ? (statValue(stats, 'bytes') as number) : null)
  const lastModified = data.last_modified ?? (typeof statValue(stats, 'last_modified') === 'string' ? (statValue(stats, 'last_modified') as string) : null)
  const hasStats = data.has_stats ?? Boolean(stats)
  const columns = (data.columns ?? []).map((c) => ({ name: c.name ?? '', data_type: c.data_type, ordinal_position: c.ordinal_position, description: c.description }))

  const kpi = (label: string, value: string, sub?: string, title?: string) => (
    <Card className="min-w-0">
      <CardHeader className="pb-2">
        <CardTitle className="text-xs font-medium text-slate-500">{label}</CardTitle>
      </CardHeader>
      <CardContent className="min-w-0">
        <div className="truncate text-xl font-bold tabular-nums leading-6 text-slate-900 dark:text-slate-100" title={title ?? value}>{value}</div>
        {sub && <div className="mt-1 truncate text-[11px] text-slate-500" title={sub}>{sub}</div>}
      </CardContent>
    </Card>
  )

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
        {kpi('Row count', formatCompactNumber(rowCount), rowCount != null ? rowCount.toLocaleString() : undefined, rowCount != null ? rowCount.toLocaleString() : undefined)}
        {kpi('Table size', formatBytes(sizeBytes), sizeBytes != null ? `${sizeBytes.toLocaleString()} bytes` : undefined, sizeBytes != null ? `${sizeBytes.toLocaleString()} bytes` : undefined)}
        {kpi('Last modified', lastModified || '—', undefined, lastModified ?? undefined)}
        {kpi('Profiled at', data.profiled_at ? relativeTime(data.profiled_at) : '—', data.profiled_at ? formatDateTime(data.profiled_at) : undefined, data.profiled_at ? formatDateTime(data.profiled_at) : undefined)}
        <Card className="min-w-0">
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-xs font-medium text-slate-500">Status</CardTitle>
          </CardHeader>
          <CardContent className="min-w-0">
            <Badge variant="palette" className={hasStats
              ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300'
              : 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'}>
              {hasStats ? 'Has Stats' : 'No Stats'}
            </Badge>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
          <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">Column Stats</CardTitle>
          <span className="text-[11px] text-slate-400">{columns.length} column{columns.length === 1 ? '' : 's'} from catalog.json</span>
        </CardHeader>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">#</th>
                  <th className="px-4 py-2.5 font-medium">Column</th>
                  <th className="px-4 py-2.5 font-medium">Type</th>
                  <th className="px-4 py-2.5 font-medium">Description / Comment</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {columns.length === 0 && (
                  <tr><td colSpan={4} className="px-4 py-8 text-center text-slate-500">No column metadata recorded.</td></tr>
                )}
                {columns.map((c, idx) => (
                  <tr key={c.name}>
                    <td className="px-4 py-2 text-slate-400 tabular-nums">{c.ordinal_position ?? idx + 1}</td>
                    <td className="px-4 py-2 font-mono text-xs">{c.name}</td>
                    <td className="px-4 py-2 font-mono text-xs text-slate-500">{c.data_type || '—'}</td>
                    <td className="px-4 py-2 text-xs text-slate-600 dark:text-slate-300">{c.description || '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>

      <div className="rounded-lg border border-slate-200 dark:border-slate-800">
        <button
          type="button"
          onClick={() => setRawOpen((o) => !o)}
          aria-expanded={rawOpen}
          className="flex w-full items-center justify-between px-4 py-2.5 text-left text-xs font-semibold text-slate-600 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800/50"
        >
          <span>Raw catalog stats JSON</span>
          <span className="text-slate-400">{rawOpen ? '−' : '+'}</span>
        </button>
        {rawOpen && (
          <pre className="max-h-72 overflow-auto border-t border-slate-200 bg-slate-50 p-3 font-mono text-[11px] leading-relaxed dark:border-slate-800 dark:bg-slate-950">
            {JSON.stringify(data.catalog_stats ?? data.column_stats ?? {}, null, 2)}
          </pre>
        )}
      </div>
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

function SemanticViewPanel({ semanticView }: { semanticView: SemanticViewMetadata }) {
  const logicalTables = (semanticView.logical_tables ?? []) as Array<Record<string, unknown>>
  const dimensions = (semanticView.dimensions ?? []) as Array<Record<string, unknown>>
  const facts = (semanticView.facts ?? []) as Array<Record<string, unknown>>
  const metrics = (semanticView.metrics ?? []) as Array<Record<string, unknown>>
  const relationships = (semanticView.relationships ?? []) as Array<Record<string, unknown>>
  if (
    logicalTables.length === 0 &&
    dimensions.length === 0 &&
    facts.length === 0 &&
    metrics.length === 0 &&
    relationships.length === 0
  ) {
    return null
  }
  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">Semantic View Structure</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-xs">
        {logicalTables.length > 0 && (
          <div>
            <div className="mb-1.5 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
              Logical Tables ({logicalTables.length})
            </div>
            <div className="grid gap-2 sm:grid-cols-2">
              {logicalTables.map((t, i) => (
                <div key={i} className="rounded-lg border border-slate-200 p-2.5 dark:border-slate-800">
                  <div className="font-mono font-semibold text-slate-800 dark:text-slate-200">{String(t.name ?? '')}</div>
                  {Boolean(t.base_table) && <div className="mt-0.5 font-mono text-[11px] text-slate-500">Base: {String(t.base_table)}</div>}
                  {Boolean(t.comment) && <div className="mt-1 text-slate-600 dark:text-slate-400">{String(t.comment)}</div>}
                </div>
              ))}
            </div>
          </div>
        )}
        <div className="grid gap-3 md:grid-cols-3">
          {([
            ['Dimensions', dimensions],
            ['Facts', facts],
            ['Metrics', metrics],
          ] as Array<[string, Array<Record<string, unknown>>]>).map(([label, items]) => (
            <div key={label} className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
              <div className="mb-2 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                {label} ({items.length})
              </div>
              {items.length === 0 ? (
                <div className="text-slate-400">None</div>
              ) : (
                <ul className="space-y-1.5">
                  {items.map((it, idx) => (
                    <li key={idx} className="border-b border-slate-100 pb-1 last:border-0 last:pb-0 dark:border-slate-800/70">
                      <div className="font-mono font-medium text-slate-800 dark:text-slate-200">{String(it.name ?? '')}</div>
                      {Boolean(it.expr) && <div className="truncate font-mono text-[11px] text-slate-500" title={String(it.expr)}>{String(it.expr)}</div>}
                      {Boolean(it.comment) && <div className="text-[11px] text-slate-500">{String(it.comment)}</div>}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          ))}
        </div>
        {relationships.length > 0 && (
          <div>
            <div className="mb-1.5 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
              Relationships ({relationships.length})
            </div>
            <div className="space-y-1">
              {relationships.map((r, i) => (
                <div key={i} className="flex flex-wrap items-center gap-2 rounded border border-slate-200 px-2.5 py-1.5 font-mono dark:border-slate-800">
                  <span className="font-semibold">{String(r.name ?? `rel_${i + 1}`)}</span>
                  <span className="text-slate-500">{String(r.from_table ?? '')} → {String(r.to_table ?? '')}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  )
}

function SecurityTab({ security }: { security: { isLoading: boolean; isError: boolean; data?: AssetSecurityDetail } }) {
  const [grantSearch, setGrantSearch] = useState('')
  if (security.isLoading) {
    return <Card><CardContent className="p-6 text-sm text-slate-500">Loading security details…</CardContent></Card>
  }
  if (security.isError || !security.data) {
    return (
      <Card>
        <CardContent className="p-6 text-sm text-slate-500">
          Security details could not be loaded for this asset.
        </CardContent>
      </Card>
    )
  }
  const data = security.data
  const q = grantSearch.trim().toLowerCase()
  const filteredGrants = (data.grants ?? []).filter(
    (g) => !q || g.grantee_name.toLowerCase().includes(q) || g.privilege.toLowerCase().includes(q) || g.grantee_type.toLowerCase().includes(q),
  )
  const kpi = (label: string, value: string | number) => (
    <Card className="min-w-0">
      <CardHeader className="pb-1.5">
        <CardTitle className="text-[11px] font-medium uppercase tracking-wide text-slate-500">{label}</CardTitle>
      </CardHeader>
      <CardContent className="min-w-0">
        <div className="truncate text-lg font-bold tabular-nums text-slate-900 dark:text-slate-100" title={String(value)}>{value}</div>
      </CardContent>
    </Card>
  )

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
        {kpi('Owner Role', data.snowflake_owner_role || '—')}
        {kpi('Secure Object', data.is_secure ? 'Yes' : 'No')}
        {kpi('Masking', data.counts.masking_policy_count)}
        {kpi('Row Access', data.counts.row_access_policy_count)}
        {kpi('Aggregation', data.counts.aggregation_policy_count)}
        {kpi('Grants', data.counts.grant_count)}
      </div>

      <Card>
        <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
          <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">
            Policies Applied ({data.policies.length})
          </CardTitle>
        </CardHeader>
        <CardContent className="p-0">
          {data.policies.length === 0 ? (
            <div className="p-6 text-center text-xs text-slate-500">
              No Snowflake policies recorded for this asset. Enable <span className="font-mono">Include Policies</span> on the Snowflake service and ensure <span className="font-mono">POLICY_REFERENCES</span> privileges are granted.
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">Policy</th>
                    <th className="px-4 py-2.5 font-medium">Kind</th>
                    <th className="px-4 py-2.5 font-medium">Target Column</th>
                    <th className="px-4 py-2.5 font-medium">Arguments</th>
                    <th className="px-4 py-2.5 font-medium">Source</th>
                    <th className="px-4 py-2.5 font-medium">Status</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                  {data.policies.map((p) => (
                    <tr key={p.id}>
                      <td className="px-4 py-2.5">
                        <div className="font-mono text-xs font-medium text-slate-800 dark:text-slate-200">{p.policy_name}</div>
                        <div className="font-mono text-[11px] text-slate-400">{p.policy_fqn}</div>
                      </td>
                      <td className="px-4 py-2.5">
                        <Badge variant="palette" className={policyKindBadgeClass(p.policy_kind)}>
                          {p.policy_kind.replace(/_/g, ' ')}
                        </Badge>
                      </td>
                      <td className="px-4 py-2.5 font-mono text-xs">
                        {p.ref_column_name || <span className="text-slate-400">Table-level</span>}
                      </td>
                      <td className="px-4 py-2.5 font-mono text-xs text-slate-500">
                        {p.ref_arg_column_names.length > 0 ? p.ref_arg_column_names.join(', ') : '—'}
                      </td>
                      <td className="px-4 py-2.5 text-xs">
                        {p.tag_name ? (
                          <Badge variant="outline" className="font-mono !text-[10px]">
                            Tag: {p.tag_name}{p.tag_value ? `=${p.tag_value}` : ''}
                          </Badge>
                        ) : (
                          <span className="text-slate-500">Direct</span>
                        )}
                      </td>
                      <td className="px-4 py-2.5">
                        <Badge variant="palette" className={p.policy_status.toUpperCase() === 'ACTIVE' ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300' : 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'}>
                          {p.policy_status}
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

      <Card>
        <CardHeader className="pb-2 flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between space-y-0">
          <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">
            Grants &amp; Privileges ({data.grants.length})
          </CardTitle>
          {data.grants.length > 0 && (
            <div className="relative w-full sm:w-64">
              <Search className="absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <Input
                value={grantSearch}
                onChange={(e) => setGrantSearch(e.target.value)}
                placeholder="Filter by role or privilege…"
                className="h-8 pl-8 text-xs"
              />
            </div>
          )}
        </CardHeader>
        <CardContent className="p-0">
          {data.grants.length === 0 ? (
            <div className="p-6 text-center text-xs text-slate-500">
              No grants recorded for this asset. Enable <span className="font-mono">Include Grants</span> on the Snowflake service and ensure <span className="font-mono">GRANTS_TO_ROLES</span> privileges are granted.
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">Grantee</th>
                    <th className="px-4 py-2.5 font-medium">Type</th>
                    <th className="px-4 py-2.5 font-medium">Privilege</th>
                    <th className="px-4 py-2.5 font-medium">Grant Option</th>
                    <th className="px-4 py-2.5 font-medium">Granted By</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                  {filteredGrants.length === 0 ? (
                    <tr><td colSpan={5} className="px-4 py-6 text-center text-xs text-slate-500">No grants match your search.</td></tr>
                  ) : (
                    filteredGrants.map((g) => (
                      <tr key={g.id}>
                        <td className="px-4 py-2 font-mono text-xs font-medium text-slate-800 dark:text-slate-200">{g.grantee_name}</td>
                        <td className="px-4 py-2"><Badge variant="outline" className="!text-[10px]">{g.grantee_type}</Badge></td>
                        <td className="px-4 py-2 font-mono text-xs">{g.privilege}</td>
                        <td className="px-4 py-2 text-xs text-slate-500">{g.grant_option ? 'Yes' : 'No'}</td>
                        <td className="px-4 py-2 font-mono text-xs text-slate-500">{g.granted_by || '—'}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}

function SampleDataTab({ sampleData }: { sampleData: { isLoading: boolean; isError: boolean; data?: AssetSampleData } }) {
  if (sampleData.isLoading) {
    return <Card><CardContent className="p-6 text-sm text-slate-500">Loading sample data…</CardContent></Card>
  }
  if (sampleData.isError || !sampleData.data) {
    return <Card><CardContent className="p-6 text-sm text-slate-500">Sample data could not be loaded.</CardContent></Card>
  }
  const data = sampleData.data
  if (!data.has_sample_data) {
    return (
      <Card>
        <CardContent className="rounded-lg p-8 text-center">
          <p className="text-sm font-medium text-slate-600 dark:text-slate-300">No sample data recorded yet</p>
          <p className="mt-1 text-xs text-slate-500">
            Enable <span className="font-mono">Include Sample Data</span> in Settings → Ingestion on the Snowflake service and run ingestion.
          </p>
        </CardContent>
      </Card>
    )
  }
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <Badge variant="outline">{data.row_count_sampled} row{data.row_count_sampled === 1 ? '' : 's'} sampled (limit {data.row_limit})</Badge>
        {data.sampled_at && (
          <span className="text-slate-500" title={formatDateTime(data.sampled_at)}>
            Sampled {relativeTime(data.sampled_at)}
          </span>
        )}
        {data.redacted_columns.length > 0 && (
          <Badge variant="palette" className={maskedBadgeClass}>
            <span className="inline-flex items-center gap-1">
              <EyeOff className="h-3 w-3" /> {data.redacted_columns.length} redacted: {data.redacted_columns.join(', ')}
            </span>
          </Badge>
        )}
      </div>

      {data.warnings.length > 0 && (
        <div className="rounded-lg border border-amber-200 bg-amber-50/70 px-3 py-2 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
          {data.warnings.map((w, i) => <div key={i}>{w}</div>)}
        </div>
      )}

      <Card>
        <CardContent className="p-0">
          <div className="max-h-[540px] overflow-auto">
            <table className="w-full text-xs">
              <thead className="sticky top-0 z-10 border-b border-slate-200 bg-slate-50 text-left text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                <tr>
                  <th className="px-3 py-2 font-medium text-slate-400">#</th>
                  {data.columns.map((c) => (
                    <th key={c.name} className="whitespace-nowrap px-3 py-2 font-mono font-medium">
                      <div className="inline-flex items-center gap-1.5">
                        <span>{c.name}</span>
                        {(c.redacted || c.is_masked) && (
                          <span
                            title={c.redact_reason || 'Redacted sensitive column'}
                            className={`inline-flex items-center gap-0.5 rounded border px-1 py-0.5 text-[9px] font-semibold uppercase leading-none ${maskedBadgeClass}`}
                          >
                            <EyeOff className="h-2.5 w-2.5" /> {c.is_masked ? 'Masked' : 'Redacted'}
                          </span>
                        )}
                      </div>
                      {c.data_type && <div className="text-[10px] font-normal text-slate-400">{c.data_type}</div>}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {data.rows.length === 0 ? (
                  <tr>
                    <td colSpan={Math.max(1, data.columns.length + 1)} className="px-4 py-8 text-center text-slate-500">
                      0 rows returned from preview query.
                    </td>
                  </tr>
                ) : (
                  data.rows.map((row, idx) => (
                    <tr key={idx} className="hover:bg-slate-50/70 dark:hover:bg-slate-800/30">
                      <td className="px-3 py-2 font-mono text-slate-400">{idx + 1}</td>
                      {data.columns.map((c) => {
                        const rawVal = row[c.name]
                        const isRedacted = c.redacted || rawVal === '[REDACTED]'
                        const display =
                          rawVal === null || rawVal === undefined
                            ? 'NULL'
                            : typeof rawVal === 'object'
                              ? JSON.stringify(rawVal)
                              : String(rawVal)
                        return (
                          <td
                            key={c.name}
                            className={`max-w-[280px] truncate px-3 py-2 font-mono ${
                              isRedacted
                                ? 'text-amber-700 dark:text-amber-300'
                                : rawVal === null || rawVal === undefined
                                  ? 'italic text-slate-400'
                                  : 'text-slate-700 dark:text-slate-300'
                            }`}
                            title={display}
                          >
                            {display}
                          </td>
                        )
                      })}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
    </div>
  )
}

function SampleQueriesPanel({
  assetId,
  queries,
  isLoading,
  canWrite,
  onCopy,
  onChanged,
}: {
  assetId: string
  queries: AssetSampleQuery[]
  isLoading: boolean
  canWrite: boolean
  onCopy: (text: string) => void
  onChanged: () => void
}) {
  const toast = useToast()
  const [adding, setAdding] = useState(false)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [sqlText, setSqlText] = useState('')
  const [isPublic, setIsPublic] = useState(false)

  const resetForm = () => {
    setAdding(false)
    setEditingId(null)
    setTitle('')
    setDescription('')
    setSqlText('')
    setIsPublic(false)
  }

  const createMut = useMutation({
    mutationFn: () => api.createSampleQuery(assetId, { title: title.trim(), description: description.trim(), sql_text: sqlText.trim(), is_public: isPublic }),
    onSuccess: () => {
      toast.success('Sample query added')
      resetForm()
      onChanged()
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const updateMut = useMutation({
    mutationFn: (qid: string) =>
      api.updateSampleQuery(assetId, qid, { title: title.trim(), description: description.trim(), sql_text: sqlText.trim(), is_public: isPublic }),
    onSuccess: () => {
      toast.success('Sample query updated')
      resetForm()
      onChanged()
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const deleteMut = useMutation({
    mutationFn: (qid: string) => api.deleteSampleQuery(assetId, qid),
    onSuccess: () => {
      toast.success('Sample query deleted')
      onChanged()
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const sourceBadge = (src: string) => {
    if (src === 'manual') return { label: 'Curated', cls: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300' }
    if (src === 'query_history') return { label: 'Popular', cls: 'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300' }
    return { label: 'Starter', cls: 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300' }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-slate-500">
          Curated, popular Snowflake SELECT queries, and starter templates for this asset.
        </p>
        {canWrite && !adding && !editingId && (
          <Button size="sm" onClick={() => { resetForm(); setAdding(true) }}>
            <Plus className="h-3.5 w-3.5" /> Add Query
          </Button>
        )}
      </div>

      {(adding || editingId) && (
        <div className="space-y-3 rounded-lg border border-emerald-200 bg-emerald-50/30 p-4 dark:border-emerald-800 dark:bg-emerald-950/20">
          <div className="text-xs font-semibold text-slate-700 dark:text-slate-200">
            {editingId ? 'Edit Sample Query' : 'New Curated Sample Query'}
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <Input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Query title" className="h-9 text-xs" />
            <Input value={description} onChange={(e) => setDescription(e.target.value)} placeholder="Optional description" className="h-9 text-xs" />
          </div>
          <textarea
            value={sqlText}
            onChange={(e) => setSqlText(e.target.value)}
            rows={5}
            placeholder="SELECT ... FROM ... LIMIT 100;"
            className="w-full rounded-md border border-slate-200 bg-white p-2.5 font-mono text-xs focus:border-emerald-400 focus:outline-none dark:border-slate-700 dark:bg-slate-950"
          />
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-slate-600 dark:text-slate-300">
              <input type="checkbox" checked={isPublic} onChange={(e) => setIsPublic(e.target.checked)} />
              Show in Marketplace (public)
            </label>
            <div className="flex gap-2">
              <Button size="sm" variant="outline" onClick={resetForm}>Cancel</Button>
              <Button
                size="sm"
                disabled={!title.trim() || !sqlText.trim() || createMut.isPending || updateMut.isPending}
                onClick={() => (editingId ? updateMut.mutate(editingId) : createMut.mutate())}
              >
                {editingId ? 'Save Changes' : 'Create Query'}
              </Button>
            </div>
          </div>
        </div>
      )}

      {isLoading ? (
        <div className="py-6 text-center text-xs text-slate-500">Loading sample queries…</div>
      ) : queries.length === 0 ? (
        <div className="rounded-lg border border-dashed border-slate-300 p-8 text-center text-xs text-slate-500 dark:border-slate-700">
          No sample queries recorded yet.
        </div>
      ) : (
        <div className="space-y-3">
          {queries.map((q) => {
            const badge = sourceBadge(q.source)
            return (
              <div key={q.id} className="rounded-lg border border-slate-200 p-3.5 dark:border-slate-800">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-sm font-semibold text-slate-800 dark:text-slate-100">{q.title}</span>
                      <Badge variant="palette" className={badge.cls}>{badge.label}</Badge>
                      {q.is_public && (
                        <Badge variant="palette" className="border-teal-200 bg-teal-50 text-teal-700 dark:border-teal-800 dark:bg-teal-950/40 dark:text-teal-300">
                          Public
                        </Badge>
                      )}
                    </div>
                    {q.description && <p className="mt-0.5 text-xs text-slate-500">{q.description}</p>}
                    <div className="mt-1 flex flex-wrap items-center gap-3 text-[11px] text-slate-400">
                      {q.execution_count > 0 && <span>{q.execution_count.toLocaleString()} executions</span>}
                      {q.avg_duration_ms != null && <span>avg {q.avg_duration_ms} ms</span>}
                      {q.last_executed_at && <span>last run {relativeTime(q.last_executed_at)}</span>}
                    </div>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button size="sm" variant="outline" onClick={() => onCopy(q.sql_text)}>
                      <Copy className="h-3 w-3" /> Copy
                    </Button>
                    {canWrite && (
                      <>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label="Edit query"
                          onClick={() => {
                            setAdding(false)
                            setEditingId(q.id)
                            setTitle(q.title)
                            setDescription(q.description)
                            setSqlText(q.sql_text)
                            setIsPublic(q.is_public)
                          }}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label="Delete query"
                          onClick={() => deleteMut.mutate(q.id)}
                        >
                          <Trash2 className="h-3.5 w-3.5 text-rose-500" />
                        </Button>
                      </>
                    )}
                  </div>
                </div>
                <pre className="mt-2.5 max-h-56 overflow-auto rounded-md border border-slate-200 bg-slate-50 p-3 font-mono text-xs leading-relaxed text-slate-700 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-300">
                  {q.sql_text}
                </pre>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

