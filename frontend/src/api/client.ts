import type { components } from './schema'

export type Schema = components['schemas']
export type MeResponse = Schema['MeResponse']
export type AdminOverview = Schema['AdminOverview']
export type AuditLogEntry = Schema['AuditLog']
export type AuditLogListResponse = Schema['AuditLogListResponse']
export type AuditLogFacetsResponse = Schema['AuditLogFacetsResponse']
export type AssetAuditHistoryResponse = Schema['AssetAuditHistoryResponse']
export type AdminUser = Schema['AdminUser']
export type AdminRole = Schema['AdminRole']
export type AdminPermission = Schema['AdminPermission']
export type DevLoginUser = Schema['DevLoginUser']
export type AuthProvidersResponse = Schema['AuthProvidersResponse']
export type LogoutResponse = Schema['LogoutResponse']
export type PingJobResponse = Schema['PingJobResponse']
export type ErrorEnvelope = Schema['ErrorEnvelope']
export type CatalogAssetListResponse = Schema['CatalogAssetListResponse']
export type CatalogFacetsResponse = Schema['CatalogFacetsResponse']
export type CatalogFacetBucket = Schema['CatalogFacetBucket']
export type CatalogColumnSearchItem = Schema['CatalogColumnSearchItem']
export type CatalogColumnSearchResponse = Schema['CatalogColumnSearchResponse']
export type CatalogAssetListItem = Schema['CatalogAssetListItem']
export type CatalogAssetDetail = Schema['CatalogAssetDetail']
export type CatalogSummary = Schema['CatalogSummary']
export type LineageGraph = Schema['LineageGraph']
export type GraphNode = Schema['GraphNode']

const API_BASE = '/api/v1'

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly requestId?: string
  readonly details?: Array<{ path?: string; message?: string }>

  constructor(status: number, envelope: ErrorEnvelope) {
    super(envelope.error.message)
    this.name = 'ApiError'
    this.status = status
    this.code = envelope.error.code
    this.requestId = envelope.error.request_id
    this.details = envelope.error.details
  }
}

function errorEnvelope(res: Response, text: string): ErrorEnvelope {
  if (text) {
    try {
      const data: unknown = JSON.parse(text)
      if (data && typeof data === 'object' && 'error' in data) {
        return data as ErrorEnvelope
      }
    } catch {
      // Proxy/server may return an HTML error page (e.g. Nginx 413); fall through to a readable envelope.
    }
  }
  const fallbackCode =
    res.status === 413
      ? 'payload_too_large'
      : res.status === 401
        ? 'unauthenticated'
        : res.status === 403
          ? 'forbidden'
          : res.status === 404
            ? 'not_found'
            : 'unknown_error'
  const fallbackMessage =
    res.status === 413
      ? 'Request too large — the payload exceeds the server upload limit.'
      : res.statusText || 'Request failed'
  return { error: { code: fallbackCode, message: fallbackMessage } }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
    ...init,
  })
  if (res.status === 204) {
    return undefined as T
  }
  const text = await res.text()
  let data: unknown
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = undefined
    }
  }
  if (!res.ok) {
    throw new ApiError(res.status, errorEnvelope(res, text))
  }
  return data as T
}

async function requestForm<T>(path: string, method: 'POST' | 'PATCH', form: FormData): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, {
    method,
    credentials: 'include',
    body: form,
  })
  const text = await res.text()
  let data: unknown
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = undefined
    }
  }
  if (!res.ok) {
    throw new ApiError(res.status, errorEnvelope(res, text))
  }
  return data as T
}

export interface CatalogListParams {
  q?: string
  search_mode?: 'hybrid' | 'lexical' | 'semantic'
  domain?: string
  asset_type?: string
  platform?: string
  service?: string
  database?: string
  schema?: string
  data_product?: string
  run_status?: string
  tag?: string
  certification?: string
  tier?: string
  owner?: string
  glossary_term?: string
  pii?: boolean
  has_policy?: boolean
  policy_kind?: string
  is_secure?: boolean
  sort?: string
  limit?: number
  offset?: number
}

interface QualityListParams {
  domain?: string
  service?: string
  status?: string
  asset_id?: string
  fqn?: string
  dimension?: string
  severity?: string
  blocking?: boolean
  level?: string
  q?: string
  page?: number
  page_size?: number
  limit?: number
  offset?: number
}

interface DqScoreListParams {
  domain?: string
  service?: string
  asset_id?: string
  fqn?: string
  data_product_code?: string
  dimension?: string
  status?: string
  source_system?: string
  q?: string
  page?: number
  page_size?: number
}

interface MarketplaceListParams {
  q?: string
  domain?: string
  state?: string
  visibility?: string
  category?: string
  dq_status?: string
  source_system?: string
  include_stale?: boolean
  page?: number
  page_size?: number
}

interface AuditLogParams {
  actor_email?: string
  actor_user_id?: string
  action?: string
  resource_type?: string
  resource_id?: string
  status?: string
  from?: string
  to?: string
  q?: string
  limit?: number
  offset?: number
}

interface AdminUsersParams {
  q?: string
  role?: string
  status?: string
  limit?: number
  offset?: number
}

export interface UserBindingInput {
  role_name: string
  domain_id?: string | null
}

function toQuery(params: Record<string, string | number | boolean | undefined>): string {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '') sp.set(k, String(v))
  }
  const s = sp.toString()
  return s ? `?${s}` : ''
}

export const api = {
  me: () => request<MeResponse>('/me'),
  authProviders: () => request<AuthProvidersResponse>('/auth/providers'),
  devUsers: () => request<{ users: DevLoginUser[] }>('/auth/dev-users'),
  devLoginUsers: () => request<{ users: DevLoginUser[] }>('/auth/dev-users'),
  devLogin: (email: string) =>
    request<MeResponse>('/auth/dev-login', { method: 'POST', body: JSON.stringify({ email }) }),
  logout: async (): Promise<LogoutResponse> => {
    const res = await request<LogoutResponse | undefined>('/auth/logout', { method: 'POST' })
    return res ?? { ok: true }
  },
  adminOverview: () => request<AdminOverview>('/admin/overview'),
  auditLogs: (params: AuditLogParams = {}) =>
    request<AuditLogListResponse>(`/audit-logs${toQuery({ ...params })}`),
  auditLogFacets: () => request<AuditLogFacetsResponse>('/audit-logs/facets'),
  auditLogExportUrl: (params: Omit<AuditLogParams, 'limit' | 'offset'> & { format?: 'csv' | 'json' } = {}) =>
    `/api/v1/audit-logs/export${toQuery({ ...params })}`,
  catalogAssetHistory: (id: string, limit = 30, offset = 0) =>
    request<AssetAuditHistoryResponse>(`/catalog/assets/${id}/history${toQuery({ limit, offset })}`),
  adminNuke: (confirm: string) =>
    request<{ ok: boolean; deleted: Record<string, number>; kept: Record<string, unknown> }>('/admin/nuke', {
      method: 'POST',
      body: JSON.stringify({ confirm }),
    }),
  adminUsers: (params: AdminUsersParams = {}) =>
    request<{ users: AdminUser[]; total: number; limit: number; offset: number }>(`/admin/users${toQuery({ ...params })}`),
  adminUserCreate: (body: { email: string; display_name: string; is_active?: boolean; bindings?: UserBindingInput[] }) =>
    request<AdminUser>('/admin/users', { method: 'POST', body: JSON.stringify(body) }),
  adminUserPatch: (id: string, body: { email?: string; display_name?: string; is_active?: boolean; bindings?: UserBindingInput[] }) =>
    request<AdminUser>(`/admin/users/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  adminUserDelete: (id: string) => request<void>(`/admin/users/${id}`, { method: 'DELETE' }),
  adminRoles: () => request<{ roles: AdminRole[] }>('/admin/roles'),
  adminRoleCreate: (body: { name: string; description?: string; permissions: string[]; is_default?: boolean }) =>
    request<AdminRole>('/admin/roles', { method: 'POST', body: JSON.stringify(body) }),
  adminRolePatch: (id: string, body: { name?: string; description?: string; permissions?: string[]; is_default?: boolean }) =>
    request<AdminRole>(`/admin/roles/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  adminRoleDelete: (id: string) => request<void>(`/admin/roles/${id}`, { method: 'DELETE' }),
  adminPermissions: () => request<{ permissions: AdminPermission[] }>('/admin/permissions'),
  ping: () => request<PingJobResponse>('/jobs/ping', { method: 'POST' }),
  catalogAssets: (params: CatalogListParams = {}, signal?: AbortSignal) =>
    request<CatalogAssetListResponse>(`/catalog/assets${toQuery({ ...params })}`, { signal }),
  catalogFacets: (params: Omit<CatalogListParams, 'limit' | 'offset' | 'sort'> = {}, signal?: AbortSignal) =>
    request<CatalogFacetsResponse>(`/catalog/facets${toQuery({ ...params })}`, { signal }),
  catalogColumnsSearch: (
    p: {
      q?: string
      search_mode?: 'hybrid' | 'lexical' | 'semantic'
      platform?: string
      domain?: string
      data_product?: string
      owner?: string
      tag?: string
      certification?: string
      limit?: number
      offset?: number
    } = {},
    signal?: AbortSignal,
  ) => request<CatalogColumnSearchResponse>(`/catalog/columns/search${toQuery({ ...p })}`, { signal }),
  catalogAssetSimilar: (id: string, limit = 5) =>
    request<SimilarAssetsResponse>(`/catalog/assets/${id}/similar${toQuery({ limit })}`),
  catalogAssetSuggestions: (id: string) =>
    request<AssetSuggestionsResponse>(`/catalog/assets/${id}/suggestions`),
  governanceDuplicates: (p: {
    min_similarity?: number
    limit?: number
    exclude_lineage?: boolean
    cross_domain_only?: boolean
  } = {}) => request<DuplicatesResponse>(`/governance/duplicates${toQuery({ ...p })}`),
  adminEmbeddingsStatus: () => request<EmbeddingsStatusResponse>('/admin/embeddings/status'),
  adminEmbeddingsBackfill: (entity_type?: string) =>
    request<{ accepted: boolean; job_id: number; entity_type: string }>('/admin/embeddings/backfill', {
      method: 'POST',
      body: JSON.stringify(entity_type ? { entity_type } : {}),
    }),
  catalogAssetDetail: (id: string, depth = 5) =>
    request<CatalogAssetDetail>(`/catalog/assets/${id}${toQuery({ depth })}`),
  catalogAssetByFqn: (fqn: string, depth = 5) =>
    request<CatalogAssetDetail>(`/catalog/assets/by-fqn/${encodeURIComponent(fqn)}${toQuery({ depth })}`),
  catalogSummary: () => request<CatalogSummary>('/catalog/summary'),
  glossaryGroups: () => request<{ groups: GlossaryGroup[] }>('/glossary/groups'),
  glossaryGroupCreate: (body: GlossaryGroupCreate) =>
    request<GlossaryGroup>('/glossary/groups', { method: 'POST', body: JSON.stringify(body) }),
  glossaryGroupPatch: (id: string, body: GlossaryGroupPatch) =>
    request<GlossaryGroup>(`/glossary/groups/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  glossaryGroupDelete: (id: string) => request<void>(`/glossary/groups/${id}`, { method: 'DELETE' }),
  glossaryTerms: (
    p: { q?: string; domain?: string; group?: string; status?: string; limit?: number; offset?: number } = {},
    signal?: AbortSignal,
  ) => request<GlossaryTermList>(`/glossary/terms${toQuery({ ...p })}`, { signal }),
  glossaryTerm: (id: string) => request<GlossaryTermDetail>(`/glossary/terms/${id}`),
  glossaryCreate: (body: GlossaryTermCreate) =>
    request<ApprovalCreated & { term?: GlossaryTerm }>('/glossary/terms', { method: 'POST', body: JSON.stringify(body) }),
  glossaryTermPatch: (id: string, body: GlossaryTermPatch) =>
    request<GlossaryTerm>(`/glossary/terms/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  glossaryTermDelete: (id: string) => request<void>(`/glossary/terms/${id}`, { method: 'DELETE' }),
  glossaryProposeUpdate: (id: string, body: Record<string, unknown>) =>
    request<ApprovalCreated>(`/glossary/terms/${id}/propose-update`, { method: 'POST', body: JSON.stringify(body) }),
  glossaryProposeDeprecate: (id: string, baseVersion: number) =>
    request<ApprovalCreated>(`/glossary/terms/${id}/propose-deprecate`, {
      method: 'POST',
      body: JSON.stringify({ base_version: baseVersion }),
    }),
  glossaryAddLink: (id: string, body: { asset_id: string; column_name?: string | null }) =>
    request<{ id: string; term_id: string; asset_id: string; column_name: string }>(
      `/glossary/terms/${id}/links`,
      { method: 'POST', body: JSON.stringify(body) },
    ),
  glossaryRemoveLink: (id: string, linkId: string) =>
    request<void>(`/glossary/terms/${id}/links/${linkId}`, { method: 'DELETE' }),
  governanceUsers: () => request<{ users: { id: string; email: string; display_name: string; is_active?: boolean }[] }>('/governance/users'),
  governanceScorecard: (domain?: string) =>
    request<GovernanceScorecard>(`/governance/scorecard${toQuery({ domain })}`),
  piiGaps: (params: {
    status?: string
    domain_id?: string
    service_id?: string
    classification_source?: string
    severity?: number
    q?: string
    limit?: number
    offset?: number
  } = {}) => request<PiiPolicyGapListResponse>(`/governance/pii-gaps${toQuery({ ...params })}`),
  piiGapsSummary: () => request<PiiPolicyGapSummary>('/governance/pii-gaps/summary'),
  scanPiiGaps: () =>
    request<{ opened: number; reopened: number; resolved: number }>('/governance/pii-gaps/scan', { method: 'POST' }),
  piiGapAction: (id: string, body: { action: 'acknowledge' | 'waive' | 'reopen'; reason?: string; waived_until?: string }) =>
    request<{ id: string; status: string; waiver_reason?: string | null; waived_until?: string | null }>(`/governance/pii-gaps/${id}/action`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  approvals: (p: { status?: string; domain?: string; mine?: boolean; actionable_only?: boolean; limit?: number; offset?: number } = {}) =>
    request<ApprovalList>(`/approvals${toQuery({ ...p })}`),
  approval: (id: string) => request<ApprovalDetail>(`/approvals/${id}`),
  approvalDecision: (id: string, decision: 'approve' | 'reject', comment?: string) =>
    request<{ request_id: string; status: string }>(`/approvals/${id}/decision`, {
      method: 'POST',
      body: JSON.stringify({ decision, comment }),
    }),
  approvalCancel: (id: string) =>
    request<{ request_id: string; status: string }>(`/approvals/${id}/cancel`, { method: 'POST' }),
  adminDomains: () => request<{ domains: AdminDomain[] }>('/admin/domains'),
  adminDomainCreate: (body: DomainCreate) =>
    request<AdminDomain>('/admin/domains', { method: 'POST', body: JSON.stringify(body) }),
  adminDomainPatch: (id: string, body: DomainPatch) =>
    request<AdminDomain>(`/admin/domains/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  adminDomainDelete: (id: string) => request<void>(`/admin/domains/${id}`, { method: 'DELETE' }),
  ingestionRuns: (p: { limit?: number; offset?: number; source_type?: string; status?: string; service_id?: string; platform?: string } = {}) =>
    request<{ runs: IngestionRun[]; total: number; limit: number; offset: number }>(`/ingestion/runs${toQuery({ ...p })}`),
  ingestionRunLogs: (runId: string, p: { limit?: number; after_id?: number; tail?: boolean } = {}) =>
    request<{ run_id: string; logs: IngestionRunLog[]; total: number }>(`/ingestion/runs/${encodeURIComponent(runId)}/logs${toQuery({ ...p })}`),
  ingestionRunLogsAll: async (runId: string): Promise<{ run_id: string; logs: IngestionRunLog[]; total: number }> => {
    const pageSize = 2000
    const logs: IngestionRunLog[] = []
    let afterId = 0
    let total = 0
    for (let page = 0; page < 100; page++) {
      const res = await api.ingestionRunLogs(runId, { limit: pageSize, after_id: afterId })
      total = res.total
      logs.push(...res.logs)
      const lastId = res.logs[res.logs.length - 1]?.id
      if (res.logs.length < pageSize || !lastId || lastId <= afterId) break
      afterId = lastId
    }
    return { run_id: runId, logs, total }
  },
  // Services & connectors (Fase 4A)
  services: (p: { platform?: string; q?: string; limit?: number; offset?: number } = {}) =>
    request<{ services: Service[]; total: number; limit: number; offset: number }>(`/services${toQuery({ ...p })}`),
  powerbiEnvDefaults: () => request<PowerbiEnvDefaults>('/services/powerbi-defaults'),
  service: (id: string) => request<Service>(`/services/${id}`),
  serviceCreate: (body: ServiceCreate) => request<Service>('/services', { method: 'POST', body: JSON.stringify(body) }),
  servicePatch: (id: string, body: ServicePatch) =>
    request<Service>(`/services/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  serviceDelete: (id: string, opts?: { delete_assets?: boolean }) =>
    request<{ deleted: boolean; assets_deleted?: number; data_products_deleted?: number; message?: string }>(
      `/services/${id}${toQuery({ delete_assets: opts?.delete_assets ? true : undefined })}`,
      { method: 'DELETE' },
    ),
  serviceTest: (id: string) =>
    request<ServiceTestResult>(`/services/${id}/test`, { method: 'POST' }),
  serviceTestConfig: (body: {
    name?: string
    platform?: string
    connection_config: Record<string, unknown>
    credentials?: Record<string, string>
    service_id?: string
  }) =>
    request<ServiceTestResult>('/services/test', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  serviceRun: (id: string, body?: { resume?: boolean }) =>
    request<{ run_id: string; job_id: number; status: string }>(`/services/${id}/run`, {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    }),
  ingestionRunProgress: (runId: string) =>
    request<IngestionRunProgress>(`/ingestion/runs/${encodeURIComponent(runId)}/progress`),
  ingestionRunRetry: (runId: string) =>
    request<{ run_id: string; job_id: number; status: string; resumed: boolean }>(
      `/ingestion/runs/${encodeURIComponent(runId)}/retry`,
      { method: 'POST' },
    ),
  ingestionSchedules: (p: { service_id?: string; is_enabled?: boolean; limit?: number; offset?: number } = {}) =>
    request<{ schedules: IngestionSchedule[]; total: number; limit: number; offset: number }>(`/ingestion/schedules${toQuery({ ...p })}`),
  ingestionSchedule: (id: string) => request<IngestionSchedule>(`/ingestion/schedules/${id}`),
  ingestionScheduleCreate: (body: IngestionScheduleCreate) =>
    request<IngestionSchedule>('/ingestion/schedules', { method: 'POST', body: JSON.stringify(body) }),
  ingestionSchedulePatch: (id: string, body: IngestionSchedulePatch) =>
    request<IngestionSchedule>(`/ingestion/schedules/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  ingestionScheduleDelete: (id: string) =>
    request<{ deleted: boolean }>(`/ingestion/schedules/${id}`, { method: 'DELETE' }),
  ingestionSchedulePreview: (body: IngestionSchedulePreviewRequest) =>
    request<IngestionSchedulePreviewResponse>('/ingestion/schedules/preview', { method: 'POST', body: JSON.stringify(body) }),
  ingestionScheduleTrigger: (id: string) =>
    request<{ run_id: string; job_id: number; status: string }>(`/ingestion/schedules/${id}/trigger`, { method: 'POST' }),
  ingestionDbtUpload: async (form: FormData) => {
    const res = await fetch('/api/v1/ingestion/dbt/upload', { method: 'POST', credentials: 'include', body: form })
    const text = await res.text()
    let data: unknown
    if (text) {
      try {
        data = JSON.parse(text)
      } catch {
        data = undefined
      }
    }
    if (!res.ok) {
      throw new ApiError(res.status, errorEnvelope(res, text))
    }
    return data as IngestionUploadAccepted
  },
  assetImpact: (id: string, depth = 5, column?: string) =>
    request<ImpactSummary>(`/catalog/assets/${id}/impact${toQuery({ depth, column })}`),
  assetEdits: (id: string, body: AssetEditRequest) =>
    request<{ mode: string; approval_request_id?: string; edit_version?: number; status?: string }>(
      `/catalog/assets/${id}/edits`,
      { method: 'POST', body: JSON.stringify(body) },
    ),
  assetQualitySummary: (id: string) =>
    request<QualitySummary>(`/catalog/assets/${id}/quality-summary`),
  assetProfile: (id: string) => request<AssetProfile>(`/catalog/assets/${id}/profile`),
  assetSecurity: (id: string) => request<AssetSecurityDetail>(`/catalog/assets/${id}/security`),
  assetSampleData: (id: string) => request<AssetSampleData>(`/catalog/assets/${id}/sample-data`),
  assetSampleQueries: (id: string) => request<{ queries: AssetSampleQuery[] }>(`/catalog/assets/${id}/sample-queries`),
  createSampleQuery: (id: string, body: SampleQueryCreate) =>
    request<AssetSampleQuery>(`/catalog/assets/${id}/sample-queries`, { method: 'POST', body: JSON.stringify(body) }),
  updateSampleQuery: (id: string, qid: string, body: SampleQueryPatch) =>
    request<AssetSampleQuery>(`/catalog/assets/${id}/sample-queries/${qid}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteSampleQuery: (id: string, qid: string) =>
    request<void>(`/catalog/assets/${id}/sample-queries/${qid}`, { method: 'DELETE' }),
  qualityAssertions: (p: QualityListParams = {}) =>
    request<QualityAssertionList>(`/quality/assertions${toQuery({ ...p })}`),
  qualitySummary: (p: QualityListParams = {}) =>
    request<QualitySummary>(`/quality/summary${toQuery({ ...p })}`),
  qualityScores: (p: DqScoreListParams = {}) =>
    request<DqScoreListResponse>(`/quality/scores${toQuery({ ...p })}`),
  assetDqScore: (id: string) =>
    request<AssetDqScoreResponse>(`/catalog/assets/${id}/dq-score`),
  marketplaceProducts: (p: MarketplaceListParams = {}, signal?: AbortSignal) =>
    request<MarketplaceProductListResponse>(`/marketplace/products${toQuery({ ...p })}`, { signal }),
  marketplaceProductDetail: (slug: string) =>
    request<MarketplaceProductDetail>(`/marketplace/products/${encodeURIComponent(slug)}`),
  marketplaceProductLineage: (slug: string) =>
    request<MarketplaceProductLineageResponse>(`/marketplace/products/${encodeURIComponent(slug)}/lineage`),
  marketplaceProductSampleData: (slug: string) =>
    request<MarketplaceProductSampleDataResponse>(`/marketplace/products/${encodeURIComponent(slug)}/sample-data`),
  // Extensible Documentation (Asset & Marketplace)
  assetDocumentationList: (assetId: string) =>
    request<DocumentationListResponse>(`/catalog/assets/${assetId}/documentation`),
  assetDocumentationCreateJSON: (assetId: string, body: { doc_type: 'markdown'; title: string; description?: string; content_text: string; sort_order?: number }) =>
    request<DocumentationItem>(`/catalog/assets/${assetId}/documentation`, { method: 'POST', body: JSON.stringify(body) }),
  assetDocumentationCreateForm: (assetId: string, form: FormData) =>
    requestForm<DocumentationItem>(`/catalog/assets/${assetId}/documentation`, 'POST', form),
  marketplaceDocumentationList: (slug: string) =>
    request<DocumentationListResponse>(`/marketplace/products/${encodeURIComponent(slug)}/documentation`),
  marketplaceDocumentationCreateJSON: (slug: string, body: { doc_type: 'markdown'; title: string; description?: string; content_text: string; sort_order?: number }) =>
    request<DocumentationItem>(`/marketplace/products/${encodeURIComponent(slug)}/documentation`, { method: 'POST', body: JSON.stringify(body) }),
  marketplaceDocumentationCreateForm: (slug: string, form: FormData) =>
    requestForm<DocumentationItem>(`/marketplace/products/${encodeURIComponent(slug)}/documentation`, 'POST', form),
  documentationPatchJSON: (docId: string, body: { title?: string; description?: string; content_text?: string; sort_order?: number }) =>
    request<DocumentationItem>(`/documentation/${docId}`, { method: 'PATCH', body: JSON.stringify(body) }),
  documentationPatchForm: (docId: string, form: FormData) =>
    requestForm<DocumentationItem>(`/documentation/${docId}`, 'PATCH', form),
  documentationDelete: (docId: string) =>
    request<void>(`/documentation/${docId}`, { method: 'DELETE' }),
  qualityCreate: (body: Record<string, unknown>) =>
    request<QualityAssertion>('/quality/assertions', { method: 'POST', body: JSON.stringify(body) }),
  // Unified tags (Fase 3.10)
  tagGroups: () => request<{ groups: TagGroup[] }>('/tag-groups'),
  tagGroupCreate: (body: TagGroupCreate) =>
    request<TagGroup>('/tag-groups', { method: 'POST', body: JSON.stringify(body) }),
  tagGroupPatch: (id: string, body: TagGroupPatch) =>
    request<TagGroup>(`/tag-groups/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  tagGroupDelete: (id: string) => request<void>(`/tag-groups/${id}`, { method: 'DELETE' }),
  tagCreate: (body: TagCreate) => request<Tag>('/tags', { method: 'POST', body: JSON.stringify(body) }),
  tagPatch: (id: string, body: TagPatch) =>
    request<Tag>(`/tags/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  tagDelete: (id: string) => request<void>(`/tags/${id}`, { method: 'DELETE' }),
  assetTagAssign: (assetId: string, body: { tag_id: string; column_name?: string | null; replace_in_group?: boolean }) =>
    request<{ asset_id: string; column_name: string; tag: Record<string, unknown> }>(`/catalog/assets/${assetId}/tags`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  assetTagUnassign: (assetId: string, tagId: string, columnName?: string) =>
    request<void>(`/catalog/assets/${assetId}/tags/${tagId}${toQuery({ column_name: columnName })}`, { method: 'DELETE' }),
}

export type GlossaryGroup = Schema['GlossaryGroup']
export type GlossaryGroupCreate = Schema['GlossaryGroupCreate']
export type GlossaryGroupPatch = Schema['GlossaryGroupPatch']
export type GlossaryTerm = Schema['GlossaryTerm']
export type GlossaryTermList = Schema['GlossaryTermList']
export type GlossaryTermDetail = Schema['GlossaryTermDetail']
export type GlossaryTermPatch = Schema['GlossaryTermPatch']
export type GovernanceScorecard = Schema['GovernanceScorecard']
export type PiiPolicyGapItem = Schema['PiiPolicyGapItem']
export type PiiPolicyGapListResponse = Schema['PiiPolicyGapListResponse']
export type PiiPolicyGapSummary = Schema['PiiPolicyGapSummary']
export type ApprovalList = Schema['ApprovalList']
export type ApprovalDetail = Schema['ApprovalDetail']
export type ApprovalStep = Schema['ApprovalStep']
export type ApprovalCreated = Schema['ApprovalCreated']
export type GlossaryTermCreate = Schema['GlossaryTermCreate']
export type ImpactSummary = Schema['ImpactSummary']
export type ImpactedAsset = Schema['ImpactSummary']['impacted_assets'][number]
export type AssetEditRequest = Schema['AssetEditRequest']
export type QualityAssertion = Schema['QualityAssertion']
export type QualityAssertionList = Schema['QualityAssertionList']
export type QualitySummary = Schema['QualitySummary']
export type DqScoreListResponse = Schema['DqScoreListResponse']
export type AssetDqScoreResponse = Schema['AssetDqScoreResponse']
export type MarketplaceProductCard = Schema['MarketplaceProductCard']
export type MarketplaceProductListResponse = Schema['MarketplaceProductListResponse']
export type MarketplaceProductDetail = Schema['MarketplaceProductDetail']
export type MarketplaceProductLineageResponse = Schema['MarketplaceProductLineageResponse']
export type MarketplaceProductSampleDataResponse = Schema['MarketplaceProductSampleDataResponse']
export type DocumentationItem = Schema['DocumentationItem']
export type DocumentationListResponse = Schema['DocumentationListResponse']
export type AssetProfile = Schema['AssetProfile']
export type AssetSecurityDetail = Schema['AssetSecurityDetail']
export type SemanticViewMetadata = Schema['SemanticViewMetadata']
export type AssetSampleData = Schema['AssetSampleData']
export type AssetSampleQuery = Schema['AssetSampleQuery']
export type SampleQueryCreate = Schema['SampleQueryCreate']
export type SampleQueryPatch = Schema['SampleQueryPatch']
export type AdminDomain = Schema['AdminDomain']
export type DomainCreate = Schema['DomainCreate']
export type DomainPatch = Schema['DomainPatch']
export type IngestionRun = Schema['IngestionRun']
export type IngestionRunProgress = Schema['IngestionRunProgress']
export type IngestionRunLog = Schema['IngestionRunLog']
export type IngestionSchedule = Schema['IngestionSchedule']
export type IngestionScheduleCreate = Schema['IngestionScheduleCreate']
export type IngestionSchedulePatch = Schema['IngestionSchedulePatch']
export type IngestionSchedulePreviewRequest = Schema['IngestionSchedulePreviewRequest']
export type IngestionSchedulePreviewResponse = Schema['IngestionSchedulePreviewResponse']
export type ServiceTestResult = {
  ok: boolean
  message: string
  capabilities: Record<string, unknown>
  logs?: IngestionRunLogEntry[]
}
export type IngestionRunLogEntry = Schema['IngestionRunLogEntry']
export type IngestionUploadAccepted = Schema['IngestionUploadAccepted']
export type Service = Schema['Service']
export type ServiceCreate = Schema['ServiceCreate']
export type ServicePatch = Schema['ServicePatch']
export type PowerbiEnvDefaults = Schema['PowerbiEnvDefaults']
export type TagItem = Schema['TagItem']
export type Tag = Schema['Tag']
export type TagGroup = Schema['TagGroup']
export type TagGroupCreate = Schema['TagGroupCreate']
export type TagGroupPatch = Schema['TagGroupPatch']
export type TagCreate = Schema['TagCreate']
export type TagPatch = Schema['TagPatch']
export type EmbeddingEntityStatus = Schema['EmbeddingEntityStatus']
export type EmbeddingsStatusResponse = Schema['EmbeddingsStatusResponse']
export type SimilarAssetItem = Schema['SimilarAssetItem']
export type SimilarAssetsResponse = Schema['SimilarAssetsResponse']
export type DuplicateAssetRef = Schema['DuplicateAssetRef']
export type DuplicatePairItem = Schema['DuplicatePairItem']
export type DuplicatesResponse = Schema['DuplicatesResponse']
export type SuggestedGlossaryTerm = Schema['SuggestedGlossaryTerm']
export type SuggestedTag = Schema['SuggestedTag']
export type AssetSuggestionsResponse = Schema['AssetSuggestionsResponse']

