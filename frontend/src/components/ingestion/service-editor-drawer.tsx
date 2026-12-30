import { useMemo, useRef, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { CheckCircle2, ChevronDown, ChevronRight, Plug, UploadCloud, X, XCircle } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { IngestionRunLogEntry, Service, ServiceCreate, ServicePatch, ServiceTestResult } from '@/api/client'
import { Badge, Button, Input } from '@/components/ui'
import { SearchableCombobox, SelectMenu } from '@/components/ui/pickers'
import { StructuredLogViewer } from '@/components/ingestion/structured-log-viewer'
import { PlatformIcon } from '@/components/platform-icon'
import { useToast } from '@/components/toast'

type ServiceFormState = {
  platform: 'snowflake' | 'dbt'
  name: string
  display_name: string
  description: string
  target_service_id: string
  is_enabled: boolean
  account: string
  username: string
  role: string
  warehouse: string
  auth_type: 'password' | 'key_pair'
  password: string
  private_key: string
  private_key_passphrase: string
  private_key_file_name: string
  databases_include: string
  schemas_exclude: string
  tables_exclude: string
  include_views: boolean
  include_ddl: boolean
  include_constraints: boolean
  include_object_tags: boolean
  include_semantic_views: boolean
  include_policies: boolean
  include_grants: boolean
  include_sample_data: boolean
  sample_rows: string
  sample_include_views: boolean
  sample_max_assets: string
  sample_skip_pii_columns: boolean
  sample_timeout_seconds: string
  include_sample_queries: boolean
  sample_queries_per_asset: string
  include_dq_scores: boolean
  dq_score_table: string
  include_marketplace_listings: boolean
  include_org_usage_listings: boolean
  fallback_tag_data_product: boolean
  include_query_history: boolean
  include_access_history: boolean
  include_get_lineage: boolean
  include_get_lineage_column: boolean
  get_lineage_max_distance: string
  query_history_lookback_hours: string
  query_history_limit: string
  query_history_incremental: boolean
  query_history_include_copy_unload: boolean
}

const emptyForm: ServiceFormState = {
  platform: 'snowflake',
  name: '',
  display_name: '',
  description: '',
  target_service_id: '',
  is_enabled: true,
  account: '',
  username: '',
  role: '',
  warehouse: '',
  auth_type: 'password',
  password: '',
  private_key: '',
  private_key_passphrase: '',
  private_key_file_name: '',
  databases_include: '',
  schemas_exclude: 'INFORMATION_SCHEMA',
  tables_exclude: '',
  include_views: true,
  include_ddl: true,
  include_constraints: true,
  include_object_tags: true,
  include_semantic_views: true,
  include_policies: true,
  include_grants: true,
  include_sample_data: false,
  sample_rows: '10',
  sample_include_views: false,
  sample_max_assets: '100',
  sample_skip_pii_columns: true,
  sample_timeout_seconds: '15',
  include_sample_queries: true,
  sample_queries_per_asset: '5',
  include_dq_scores: false,
  dq_score_table: '',
  include_marketplace_listings: true,
  include_org_usage_listings: true,
  fallback_tag_data_product: false,
  include_query_history: false,
  include_access_history: false,
  include_get_lineage: false,
  include_get_lineage_column: false,
  get_lineage_max_distance: '10',
  query_history_lookback_hours: '24',
  query_history_limit: '1000',
  query_history_incremental: false,
  query_history_include_copy_unload: false,
}

function formFromService(s: Service): ServiceFormState {
  const cfg = (s.connection_config ?? {}) as Record<string, unknown>
  const str = (k: string) => (typeof cfg[k] === 'string' ? (cfg[k] as string) : '')
  const list = (k: string) => (Array.isArray(cfg[k]) ? (cfg[k] as unknown[]).map(String).join(', ') : '')
  const bool = (k: string, dflt: boolean) => (typeof cfg[k] === 'boolean' ? (cfg[k] as boolean) : dflt)
  const num = (k: string, dflt: number) =>
    typeof cfg[k] === 'number' || typeof cfg[k] === 'string' ? String(cfg[k]) : String(dflt)
  return {
    ...emptyForm,
    platform: s.platform === 'dbt' ? 'dbt' : 'snowflake',
    name: s.name,
    display_name: s.display_name,
    description: s.description,
    target_service_id: s.target_service_id ?? '',
    is_enabled: s.is_enabled,
    account: str('account'),
    username: str('username'),
    role: str('role'),
    warehouse: str('warehouse'),
    auth_type: str('auth_type') === 'key_pair' ? 'key_pair' : 'password',
    password: '',
    private_key: '',
    private_key_passphrase: '',
    private_key_file_name: '',
    databases_include: list('databases_include'),
    schemas_exclude: list('schemas_exclude'),
    tables_exclude: list('tables_exclude'),
    include_views: bool('include_views', true),
    include_ddl: bool('include_ddl', true),
    include_constraints: bool('include_constraints', true),
    include_object_tags: bool('include_object_tags', true),
    include_semantic_views: bool('include_semantic_views', true),
    include_policies: bool('include_policies', true),
    include_grants: bool('include_grants', true),
    include_sample_data: bool('include_sample_data', false),
    sample_rows: num('sample_rows', 10),
    sample_include_views: bool('sample_include_views', false),
    sample_max_assets: num('sample_max_assets', 100),
    sample_skip_pii_columns: bool('sample_skip_pii_columns', true),
    sample_timeout_seconds: num('sample_timeout_seconds', 15),
    include_sample_queries: bool('include_sample_queries', true),
    sample_queries_per_asset: num('sample_queries_per_asset', 5),
    include_dq_scores: bool('include_dq_scores', false),
    dq_score_table: str('dq_score_table'),
    include_marketplace_listings: bool('include_marketplace_listings', true),
    include_org_usage_listings: bool('include_org_usage_listings', true),
    fallback_tag_data_product: bool('fallback_tag_data_product', false),
    include_query_history: bool('include_query_history', false),
    include_access_history: bool('include_access_history', false),
    include_get_lineage: bool('include_get_lineage', false),
    include_get_lineage_column: bool('include_get_lineage_column', false),
    get_lineage_max_distance: str('get_lineage_max_distance') || '10',
    query_history_lookback_hours: num('query_history_lookback_hours', 24),
    query_history_limit: num('query_history_limit', 1000),
    query_history_incremental: bool('query_history_incremental', false),
    query_history_include_copy_unload: bool('query_history_include_copy_unload', false),
  }
}

const splitList = (raw: string): string[] =>
  raw
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean)

function buildConnectionConfig(f: ServiceFormState): Record<string, unknown> {
  if (f.platform === 'dbt') return {}
  const cfg: Record<string, unknown> = {
    account: f.account.trim(),
    username: f.username.trim(),
    role: f.role.trim(),
    warehouse: f.warehouse.trim(),
    auth_type: f.auth_type,
    databases_include: splitList(f.databases_include).map((d) => d.toUpperCase()),
    schemas_exclude: splitList(f.schemas_exclude).map((d) => d.toUpperCase()),
    tables_exclude: splitList(f.tables_exclude),
    include_views: f.include_views,
    include_ddl: f.include_ddl,
    include_constraints: f.include_constraints,
    include_object_tags: f.include_object_tags,
    include_semantic_views: f.include_semantic_views,
    include_policies: f.include_policies,
    include_grants: f.include_grants,
    include_sample_data: f.include_sample_data,
    sample_rows: Number(f.sample_rows) || 10,
    sample_include_views: f.sample_include_views,
    sample_max_assets: Number(f.sample_max_assets) || 100,
    sample_skip_pii_columns: f.sample_skip_pii_columns,
    sample_timeout_seconds: Number(f.sample_timeout_seconds) || 15,
    include_sample_queries: f.include_sample_queries,
    sample_queries_per_asset: Number(f.sample_queries_per_asset) || 5,
    include_dq_scores: f.include_dq_scores,
    dq_score_table: f.dq_score_table.trim(),
    include_marketplace_listings: f.include_marketplace_listings,
    include_org_usage_listings: f.include_org_usage_listings,
    fallback_tag_data_product: f.fallback_tag_data_product,
    include_query_history: f.include_query_history,
    include_access_history: f.include_access_history,
    include_get_lineage: f.include_get_lineage,
    include_get_lineage_column: f.include_get_lineage_column,
    get_lineage_max_distance: f.get_lineage_max_distance.trim() || '10',
    query_history_lookback_hours: f.query_history_lookback_hours.trim() || '24',
    query_history_limit: f.query_history_limit.trim() || '1000',
    query_history_incremental: f.query_history_incremental,
    query_history_include_copy_unload: f.query_history_include_copy_unload,
  }
  return cfg
}

// Credentials are typed/uploaded in the form, sent separately and stored
// encrypted at rest (never in connection_config, never returned by the API).
function buildCredentials(f: ServiceFormState): Record<string, string> {
  const creds: Record<string, string> = {}
  if (f.platform !== 'snowflake') return creds
  if (f.auth_type === 'password') {
    if (f.password.trim()) creds.password = f.password.trim()
  } else {
    if (f.private_key.trim()) creds.private_key = f.private_key.trim()
    if (f.private_key_passphrase.trim()) creds.private_key_passphrase = f.private_key_passphrase.trim()
  }
  return creds
}

function Field({
  label,
  children,
  hint,
  badge,
}: {
  label: string
  children: React.ReactNode
  hint?: string
  badge?: React.ReactNode
}) {
  return (
    <div className="min-w-0">
      <div className="mb-1 flex items-center justify-between gap-2">
        <label className="block text-[11px] font-semibold uppercase tracking-wider text-slate-500">{label}</label>
        {badge}
      </div>
      {children}
      {hint && <p className="mt-1 text-[11px] text-slate-400">{hint}</p>}
    </div>
  )
}

function ToggleRow({
  label,
  description,
  checked,
  onChange,
}: {
  label: string
  description: string
  checked: boolean
  onChange: (v: boolean) => void
}) {
  return (
    <div className="flex items-center justify-between gap-4 py-2.5">
      <div className="min-w-0">
        <div className="text-sm font-medium text-slate-800 dark:text-slate-100">{label}</div>
        <div className="text-xs text-slate-500">{description}</div>
      </div>
      <button
        type="button"
        role="switch"
        aria-checked={checked}
        aria-label={label}
        onClick={() => onChange(!checked)}
        className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors ${checked ? 'bg-emerald-600' : 'bg-slate-300 dark:bg-slate-600'}`}
      >
        <span className={`inline-block h-4 w-4 transform rounded-full bg-white shadow transition-transform ${checked ? 'translate-x-4' : 'translate-x-0.5'}`} />
      </button>
    </div>
  )
}

function SectionCard({
  title,
  description,
  children,
}: {
  title: string
  description: string
  children: React.ReactNode
}) {
  return (
    <section className="rounded-lg border border-slate-200 p-4 dark:border-slate-800">
      <div className="mb-3">
        <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-500">{title}</h3>
        <p className="mt-0.5 text-xs text-slate-400">{description}</p>
      </div>
      {children}
    </section>
  )
}

// Capability checklist shown instead of raw DEBUG dump.
const CAPABILITY_ROWS: { key: string; label: string; help: string }[] = [
  { key: 'get_ddl_accessible', label: 'GET_DDL', help: 'Object DDL for SQL preview and lineage parsing' },
  { key: 'tag_references_accessible', label: 'TAG_REFERENCES', help: 'Snowflake object tags for governance' },
  { key: 'object_dependencies', label: 'OBJECT_DEPENDENCIES', help: 'Snowsight-style table lineage (ACCOUNT_USAGE)' },
  { key: 'get_lineage', label: 'GET_LINEAGE', help: 'SNOWFLAKE.CORE.GET_LINEAGE capability (opt-in, expensive)' },
  { key: 'constraints_accessible', label: 'PRIMARY / FOREIGN KEYS', help: 'SHOW PRIMARY KEYS and SHOW IMPORTED KEYS' },
  { key: 'semantic_views_accessible', label: 'SEMANTIC VIEWS', help: 'SHOW / DESCRIBE SEMANTIC VIEW metadata and lineage' },
  { key: 'policy_references_accessible', label: 'POLICY_REFERENCES', help: 'Masking, row access, aggregation, and tag-based policies' },
  { key: 'grants_accessible', label: 'GRANTS_TO_ROLES', help: 'Object grants and role privileges from ACCOUNT_USAGE' },
  { key: 'internal_marketplace_accessible', label: 'INTERNAL MARKETPLACE', help: 'Snowflake Organizational Listings (SHOW AVAILABLE LISTINGS / INFORMATION_SCHEMA.LISTINGS)' },
]

function capabilityStatus(value: unknown): 'ok' | 'fail' | 'unknown' {
  if (value === true) return 'ok'
  if (value === false) return 'fail'
  return 'unknown'
}

function TestResultPanel({
  result,
  defaultShowLogs,
}: {
  result: ServiceTestResult & { capabilities?: Record<string, unknown> }
  defaultShowLogs?: boolean
}) {
  const [showLogs, setShowLogs] = useState(Boolean(defaultShowLogs))
  const caps = result.capabilities ?? {}
  const logs = result.logs ?? []
  const warnings = (caps.warnings as unknown[] | undefined) ?? []
  return (
    <div className={`rounded-lg border text-xs ${result.ok ? 'border-emerald-200 bg-emerald-50/60 dark:border-emerald-800 dark:bg-emerald-950/20' : 'border-rose-200 bg-rose-50/60 dark:border-rose-800 dark:bg-rose-950/20'}`}>
      <div className="flex items-start gap-2 px-3 py-2.5">
        {result.ok ? (
          <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
        ) : (
          <XCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />
        )}
        <div className="min-w-0 flex-1 space-y-2">
          <div className={`text-sm font-medium break-words ${result.ok ? 'text-emerald-800 dark:text-emerald-200' : 'text-rose-800 dark:text-rose-200'}`}>
            {result.message}
          </div>

          {/* Capability checklist (2-col compact grid) */}
          {result.ok && (
            <div className="grid grid-cols-1 gap-x-4 gap-y-1.5 sm:grid-cols-2">
              {CAPABILITY_ROWS.map((row) => {
                const status = capabilityStatus(caps[row.key])
                return (
                  <div key={row.key} className="flex items-start gap-1.5" title={row.help}>
                    {status === 'ok' ? (
                      <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
                    ) : status === 'fail' ? (
                      <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-rose-500" />
                    ) : (
                      <span className="mt-0.5 inline-block h-3.5 w-3.5 shrink-0 rounded-full border border-slate-300 dark:border-slate-600" />
                    )}
                    <div className="min-w-0">
                      <div className="font-semibold text-slate-700 dark:text-slate-200">{row.label}</div>
                      <div className="text-[11px] text-slate-500">{row.help}</div>
                    </div>
                  </div>
                )
              })}
            </div>
          )}

          {Array.isArray(caps.databases_found) && (caps.databases_found as string[]).length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[10px] font-semibold uppercase tracking-wider text-slate-500">Databases found</span>
              {(caps.databases_found as string[]).map((d) => (
                <Badge key={d} variant="outline" className="!text-[10px]">{d}</Badge>
              ))}
            </div>
          )}

          {warnings.length > 0 && (
            <div className="rounded-md border border-amber-200 bg-amber-50 px-2.5 py-1.5 text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
              <div className="font-semibold">Warnings ({warnings.length})</div>
              <ul className="mt-0.5 list-disc space-y-0.5 pl-4">
                {warnings.map((w, i) => <li key={i} className="break-words">{String(w)}</li>)}
              </ul>
            </div>
          )}

          {logs.length > 0 && (
            <div>
              <button
                type="button"
                onClick={() => setShowLogs((v) => !v)}
                className="inline-flex items-center gap-1 text-[11px] font-medium text-slate-600 hover:text-emerald-700 dark:text-slate-300 dark:hover:text-emerald-400"
              >
                {showLogs ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
                {showLogs ? 'Hide connection log' : `Show connection log (${logs.length} entries)`}
              </button>
              {showLogs && (
                <div className="mt-1.5">
                  <StructuredLogViewer
                    entries={logs as IngestionRunLogEntry[]}
                    defaultFilter="all"
                    maxHeightClass="max-h-72"
                    filename="test-connection.log"
                  />
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------------------

export function ServiceEditorDrawer({
  open,
  editing,
  services,
  onClose,
  onSaved,
  onUpload,
}: {
  open: boolean
  editing: Service | null
  services: Service[]
  onClose: () => void
  onSaved: () => void
  onUpload?: (s: Service) => void
}) {
  const toast = useToast()
  const [step, setStep] = useState<'pick' | 'form'>(editing ? 'form' : 'pick')
  const [form, setForm] = useState<ServiceFormState>(editing ? formFromService(editing) : emptyForm)
  const [testResult, setTestResult] = useState<ServiceTestResult | null>(null)
  const [credStatus, setCredStatus] = useState<Record<string, boolean>>({})

  // Reset when drawer opens with a different editing target.
  const lastKey = useRef<string>('__init__')
  const key = `${open ? 'open' : 'closed'}:${editing?.id ?? 'new'}`
  if (key !== lastKey.current) {
    lastKey.current = key
    if (open) {
      setStep(editing ? 'form' : 'pick')
      setForm(editing ? formFromService(editing) : emptyForm)
      setTestResult(
        editing?.last_test_result
          ? {
              ok: editing.last_test_status === 'ok',
              message: typeof editing.last_test_result.message === 'string' ? editing.last_test_result.message : editing.last_test_message ?? '',
              capabilities: (editing.last_test_result.capabilities as Record<string, unknown> | undefined) ?? {},
            }
          : null,
      )
      if (editing) {
        void api.service(editing.id).then((s) => setCredStatus(s.credentials_configured ?? {})).catch(() => setCredStatus({}))
      } else {
        setCredStatus({})
      }
    }
  }

  const set = <K extends keyof ServiceFormState>(k: K, v: ServiceFormState[K]) =>
    setForm((f) => ({ ...f, [k]: v }))

  const save = useMutation({
    mutationFn: async () => {
      const payload: ServiceCreate = {
        name: form.name.trim().toLowerCase(),
        display_name: form.display_name.trim() || form.name.trim().toLowerCase(),
        platform: form.platform,
        description: form.description.trim(),
        target_service_id: form.platform === 'dbt' && form.target_service_id ? form.target_service_id : null,
        connection_config: buildConnectionConfig(form),
        credentials: buildCredentials(form),
        is_enabled: form.is_enabled,
      }
      if (editing) {
        const patch: ServicePatch = {
          display_name: payload.display_name,
          platform: payload.platform,
          description: payload.description,
          connection_config: payload.connection_config,
          credentials: buildCredentials(form),
          is_enabled: payload.is_enabled,
        }
        if (form.platform === 'dbt') {
          if (form.target_service_id) patch.target_service_id = form.target_service_id
          else patch.clear_target_service_id = true
        }
        return api.servicePatch(editing.id, patch)
      }
      return api.serviceCreate(payload)
    },
    onSuccess: (saved) => {
      toast.success(editing ? `Service ${saved.display_name} updated` : `Service ${saved.display_name} created`)
      onSaved()
      onClose()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const testConn = useMutation({
    mutationFn: async () => {
      // Always test the values currently in the form — never save or read the saved config.
      return api.serviceTestConfig({
        name: form.name.trim().toLowerCase(),
        platform: form.platform,
        connection_config: buildConnectionConfig(form),
        credentials: buildCredentials(form),
        service_id: editing?.id,
      })
    },
    onSuccess: (res) => {
      setTestResult(res)
      if (res.ok) toast.success(res.message)
      else toast.error(res.message)
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? `${err.status} ${err.message}` : String(err)
      setTestResult({ ok: false, message: msg, capabilities: {} })
      toast.error(msg)
    },
  })

  const warehouseOptions = useMemo(
    () => services.filter((s) => s.platform !== 'dbt' && s.id !== editing?.id),
    [services, editing],
  )
  const targetOptions = useMemo(
    () => [
      { value: '', label: 'None (standalone dbt service)' },
      ...warehouseOptions.map((s) => ({ value: s.id, label: s.display_name, description: s.name, badge: s.platform })),
    ],
    [warehouseOptions],
  )

  if (!open) return null
  return (
    <div className="fixed inset-0 z-50 flex justify-end bg-black/40" onClick={onClose}>
      <div
        className="flex h-full w-full max-w-3xl flex-col border-l border-slate-200 bg-white shadow-2xl dark:border-slate-800 dark:bg-slate-950"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Sticky Header */}
        <div className="flex items-start justify-between gap-3 border-b border-slate-200 px-6 py-4 dark:border-slate-800">
          <div className="min-w-0">
            <h2 className="truncate text-base font-semibold">
              {editing ? `Edit Service — ${editing.display_name}` : 'Add Service'}
            </h2>
            <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-slate-500">
              {form.name && <span className="font-mono">{form.name}</span>}
              <Badge variant="outline" className="inline-flex items-center gap-1 !text-[10px]">
                <PlatformIcon platform={form.platform} className="h-3 w-3" /> {form.platform}
              </Badge>
              {editing?.target_service_name && (
                <span className="font-mono">→ {editing.target_service_name}</span>
              )}
            </div>
          </div>
          {editing && editing.platform === 'dbt' && onUpload && (
            <Button type="button" variant="outline" size="sm" onClick={() => onUpload(editing)}>
              <UploadCloud className="h-3.5 w-3.5" /> Upload Artifacts
            </Button>
          )}
          <Button variant="ghost" size="icon" onClick={onClose} aria-label="Close">
            <X className="h-4 w-4" />
          </Button>
        </div>

        {/* Scrollable Body */}
        <div className="flex-1 overflow-y-auto px-6 py-5">
          {step === 'pick' ? (
            <div className="space-y-3">
              <p className="text-sm text-slate-500">Choose a connector type.</p>
              <div className="grid grid-cols-2 gap-3">
                {(['snowflake', 'dbt'] as const).map((p) => (
                  <button
                    key={p}
                    type="button"
                    onClick={() => {
                      setForm((f) => ({
                        ...f,
                        platform: p,
                        name: p === 'snowflake' ? '' : 'dbt_amman_platform',
                        display_name: p === 'snowflake' ? '' : 'dbt Amman Platform',
                      }))
                      setStep('form')
                    }}
                    className="flex flex-col items-start gap-2 rounded-lg border border-slate-200 p-4 text-left transition-colors hover:border-emerald-400 hover:bg-emerald-50/40 dark:border-slate-700 dark:hover:border-emerald-700 dark:hover:bg-emerald-950/20"
                  >
                    <div className="flex items-center gap-2">
                      <PlatformIcon platform={p} className="h-4 w-4" />
                      <span className="font-semibold">{p === 'snowflake' ? 'Snowflake' : 'dbt'}</span>
                    </div>
                    <span className="text-xs text-slate-500">
                      {p === 'snowflake'
                        ? 'Physical metadata: tables, views, columns, PK/FK, DDL, object tags'
                        : 'dbt artifacts (manifest/catalog/run_results) uploaded from the UI'}
                    </span>
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <div className="space-y-4">
              {!editing && (
                <button
                  type="button"
                  onClick={() => setStep('pick')}
                  className="inline-flex items-center gap-1 text-xs text-slate-500 hover:text-emerald-700"
                >
                  ← Change connector ({form.platform})
                </button>
              )}

              {/* 1. Identity */}
              <SectionCard title="Identity" description="How this connector is named and described in LensaData.">
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="Name (slug)" hint="Lowercase slug, ^[a-z0-9_$-]+$">
                    <Input
                      value={form.name}
                      disabled={Boolean(editing)}
                      onChange={(e) => set('name', e.target.value.toLowerCase())}
                      placeholder={form.platform === 'snowflake' ? 'amman_snowflake' : 'dbt_amman_platform'}
                      className="font-mono text-xs"
                    />
                  </Field>
                  <Field label="Display Name">
                    <Input value={form.display_name} onChange={(e) => set('display_name', e.target.value)} placeholder="Amman Snowflake" />
                  </Field>
                  <div className="sm:col-span-2">
                    <Field label="Description">
                      <Input value={form.description} onChange={(e) => set('description', e.target.value)} placeholder="Optional description" />
                    </Field>
                  </div>
                </div>
              </SectionCard>

              {form.platform === 'snowflake' ? (
                <>
                  {/* 2. Connection & Authentication */}
                  <SectionCard title="Connection & Authentication" description="Snowflake account, credentials, and secret env var references.">
                    <div className="space-y-3">
                      <div className="grid gap-3 sm:grid-cols-2">
                        <Field label="Account" hint="org-account, e.g. abc123.ap-southeast-3.aws">
                          <Input value={form.account} onChange={(e) => set('account', e.target.value)} placeholder="ce72134.ap-southeast-3.aws" />
                        </Field>
                        <Field label="Username">
                          <Input value={form.username} onChange={(e) => set('username', e.target.value)} placeholder="SVC_LENSADATA_INGEST" />
                        </Field>
                        <Field label="Role">
                          <Input value={form.role} onChange={(e) => set('role', e.target.value)} placeholder="RL_INGESTION_LENSADATA" />
                        </Field>
                        <Field label="Warehouse">
                          <Input value={form.warehouse} onChange={(e) => set('warehouse', e.target.value)} placeholder="WH_OPS_XS" />
                        </Field>
                      </div>
                      <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]">
                        <Field label="Auth Type">
                          <SelectMenu
                            value={form.auth_type}
                            onValueChange={(v) => set('auth_type', v as 'password' | 'key_pair')}
                            options={[
                              { value: 'password', label: 'Password' },
                              { value: 'key_pair', label: 'Key-Pair RSA' },
                            ]}
                          />
                        </Field>
                        {form.auth_type === 'password' ? (
                          <Field
                            label="Password"
                            hint={
                              editing && credStatus.password
                                ? 'Saved encrypted. Leave blank to keep the current password.'
                                : 'Typed here and stored encrypted at rest. Never shown again after saving.'
                            }
                            badge={
                              editing && credStatus.password ? (
                                <Badge variant="outline" className="border-emerald-300 text-emerald-700 dark:border-emerald-800 dark:text-emerald-300">
                                  Saved
                                </Badge>
                              ) : undefined
                            }
                          >
                            <Input
                              type="password"
                              autoComplete="new-password"
                              value={form.password}
                              onChange={(e) => set('password', e.target.value)}
                              placeholder={editing && credStatus.password ? '••••••••  (unchanged)' : 'Enter Snowflake password'}
                              className="font-mono text-xs"
                            />
                          </Field>
                        ) : (
                          <div className="grid gap-3">
                            <Field
                              label="Private Key (PEM / .p8)"
                              hint="Upload the RSA private key file. Stored encrypted; never shown again after saving."
                              badge={
                                editing && credStatus.private_key ? (
                                  <Badge variant="outline" className="border-emerald-300 text-emerald-700 dark:border-emerald-800 dark:text-emerald-300">
                                    Saved
                                  </Badge>
                                ) : undefined
                              }
                            >
                              <div className="flex items-center gap-2">
                                <input
                                  type="file"
                                  accept=".p8,.pem,.key,.txt"
                                  aria-label="Upload private key file"
                                  onChange={async (e) => {
                                    const f = e.target.files?.[0]
                                    if (!f) return
                                    const text = await f.text()
                                    setForm((prev) => ({ ...prev, private_key: text, private_key_file_name: f.name }))
                                    e.target.value = ''
                                  }}
                                  className="block w-full text-xs text-slate-600 file:mr-2 file:rounded-md file:border file:border-slate-200 file:bg-white file:px-3 file:py-1.5 file:text-xs file:font-medium file:text-slate-700 hover:file:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300 dark:file:border-slate-700 dark:file:bg-slate-900 dark:file:text-slate-200"
                                />
                              </div>
                              {(form.private_key_file_name || form.private_key) && (
                                <p className="mt-1 text-[11px] text-emerald-700 dark:text-emerald-400">
                                  {form.private_key_file_name ? `Loaded: ${form.private_key_file_name}` : 'Private key loaded'}
                                  {' · '}
                                  <button
                                    type="button"
                                    onClick={() => setForm((prev) => ({ ...prev, private_key: '', private_key_file_name: '' }))}
                                    className="underline hover:text-rose-600"
                                  >
                                    Remove
                                  </button>
                                </p>
                              )}
                            </Field>
                            <Field label="Passphrase (optional)" hint="Only if the private key is encrypted.">
                              <Input
                                type="password"
                                autoComplete="new-password"
                                value={form.private_key_passphrase}
                                onChange={(e) => set('private_key_passphrase', e.target.value)}
                                placeholder={editing && credStatus.private_key_passphrase ? '••••••••  (unchanged)' : 'Private key passphrase'}
                                className="font-mono text-xs"
                              />
                            </Field>
                          </div>
                        )}
                      </div>
                    </div>
                  </SectionCard>

                  {/* 3. Scope Filters */}
                  <SectionCard title="Scope Filters" description="Limit which databases, schemas, and tables are extracted.">
                    <div className="grid gap-3 sm:grid-cols-2">
                      <div className="sm:col-span-2">
                        <Field label="Databases Include" hint="Comma-separated; empty = all non-system databases">
                          <Input
                            value={form.databases_include}
                            onChange={(e) => set('databases_include', e.target.value)}
                            placeholder="DEV_ENT_AMMAN_DATA"
                            className="font-mono text-xs"
                          />
                        </Field>
                      </div>
                      <Field label="Schemas Exclude" hint="Comma-separated, wildcard * supported">
                        <Input
                          value={form.schemas_exclude}
                          onChange={(e) => set('schemas_exclude', e.target.value)}
                          placeholder="INFORMATION_SCHEMA"
                          className="font-mono text-xs"
                        />
                      </Field>
                      <Field label="Tables Exclude" hint="Comma-separated, wildcard * supported">
                        <Input
                          value={form.tables_exclude}
                          onChange={(e) => set('tables_exclude', e.target.value)}
                          placeholder=""
                          className="font-mono text-xs"
                        />
                      </Field>
                    </div>
                  </SectionCard>

                  {/* 4. Extraction Options */}
                  <SectionCard title="Extraction Options" description="Toggle optional metadata that requires extra Snowflake calls or privileges.">
                    <div className="divide-y divide-slate-100 dark:divide-slate-800">
                      <ToggleRow
                        label="Include Views"
                        description="Extract standard, materialized, and secure views."
                        checked={form.include_views}
                        onChange={(v) => set('include_views', v)}
                      />
                      <ToggleRow
                        label="Include DDL"
                        description="Fetch object DDL via GET_DDL for SQL preview and lineage parsing."
                        checked={form.include_ddl}
                        onChange={(v) => set('include_ddl', v)}
                      />
                      <ToggleRow
                        label="Include PK/FK Constraints"
                        description="Ingest primary and foreign keys from SHOW KEYS."
                        checked={form.include_constraints}
                        onChange={(v) => set('include_constraints', v)}
                      />
                      <ToggleRow
                        label="Include Object Tags"
                        description="Sync Snowflake governance tags into the unified tag catalog."
                        checked={form.include_object_tags}
                        onChange={(v) => set('include_object_tags', v)}
                      />
                      <ToggleRow
                        label="Include Semantic Views"
                        description="Extract Snowflake Semantic Views (SHOW / DESCRIBE SEMANTIC VIEW), dimensions, facts, metrics, and source table lineage."
                        checked={form.include_semantic_views}
                        onChange={(v) => set('include_semantic_views', v)}
                      />
                      <ToggleRow
                        label="Include Policies Applied"
                        description="Sync Masking, Row Access, Aggregation, Projection, and tag-based policies from POLICY_REFERENCES."
                        checked={form.include_policies}
                        onChange={(v) => set('include_policies', v)}
                      />
                      <ToggleRow
                        label="Include Grants / Privileges"
                        description="Sync role privileges from ACCOUNT_USAGE.GRANTS_TO_ROLES (with limited SHOW GRANTS fallback)."
                        checked={form.include_grants}
                        onChange={(v) => set('include_grants', v)}
                      />
                      <ToggleRow
                        label="Include Sample Data (Opt-in)"
                        description="Preview up to 10–50 rows per table. Touches actual table data and uses warehouse credits; masked/PII columns are redacted when Skip PII is enabled."
                        checked={form.include_sample_data}
                        onChange={(v) => set('include_sample_data', v)}
                      />
                      {form.include_sample_data && (
                        <div className="space-y-3 py-2.5 pl-3">
                          <div className="grid grid-cols-3 gap-3">
                            <Field label="Sample Rows (1–50)">
                              <Input
                                value={form.sample_rows}
                                onChange={(e) => set('sample_rows', e.target.value)}
                                inputMode="numeric"
                                className="h-9"
                              />
                            </Field>
                            <Field label="Max Assets (1–1000)">
                              <Input
                                value={form.sample_max_assets}
                                onChange={(e) => set('sample_max_assets', e.target.value)}
                                inputMode="numeric"
                                className="h-9"
                              />
                            </Field>
                            <Field label="Timeout (5–60s)">
                              <Input
                                value={form.sample_timeout_seconds}
                                onChange={(e) => set('sample_timeout_seconds', e.target.value)}
                                inputMode="numeric"
                                className="h-9"
                              />
                            </Field>
                          </div>
                          <ToggleRow
                            label="Redact PII / Restricted / Masked Columns"
                            description="Skip selecting masked or PII-tagged columns and replace values with [REDACTED]."
                            checked={form.sample_skip_pii_columns}
                            onChange={(v) => set('sample_skip_pii_columns', v)}
                          />
                          <ToggleRow
                            label="Include Views in Sampling"
                            description="Off by default to avoid expensive full scans on complex views."
                            checked={form.sample_include_views}
                            onChange={(v) => set('sample_include_views', v)}
                          />
                        </div>
                      )}
                      <ToggleRow
                        label="Include Sample Queries"
                        description="Extract top popular SELECT queries per asset from ACCOUNT_USAGE.QUERY_HISTORY (SQL pushdown) with safe starter query fallback."
                        checked={form.include_sample_queries}
                        onChange={(v) => set('include_sample_queries', v)}
                      />
                      {form.include_sample_queries && (
                        <div className="py-2.5 pl-3">
                          <Field label="Sample Queries per Asset (1–20)">
                            <Input
                              value={form.sample_queries_per_asset}
                              onChange={(e) => set('sample_queries_per_asset', e.target.value)}
                              inputMode="numeric"
                              className="h-9 w-28"
                            />
                          </Field>
                        </div>
                      )}
                      <ToggleRow
                        label="Include Internal Marketplace Listings"
                        description="Sync Data Products from Snowflake Internal Marketplace / Organizational Listings (SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE & SHOW LISTINGS)."
                        checked={form.include_marketplace_listings}
                        onChange={(v) => set('include_marketplace_listings', v)}
                      />
                      {form.include_marketplace_listings && (
                        <div className="space-y-1 pl-3">
                          <ToggleRow
                            label="Enrich with ORGANIZATION_USAGE.LISTINGS"
                            description="Optional enrichment when role has GLOBALORGADMIN / ORGANIZATION_SECURITY_VIEWER (graceful fallback if unavailable)."
                            checked={form.include_org_usage_listings}
                            onChange={(v) => set('include_org_usage_listings', v)}
                          />
                          <ToggleRow
                            label="Fallback to Snowflake TAG_DATA_PRODUCT (Trial / Single-Account Only)"
                            description="Off by default. Only when Organizational Listings are empty, groups Snowflake objects carrying TAG_DATA_PRODUCT into virtual listings (never reads dbt tags)."
                            checked={form.fallback_tag_data_product}
                            onChange={(v) => set('fallback_tag_data_product', v)}
                          />
                        </div>
                      )}
                      <ToggleRow
                        label="Include External Snowflake DQ Scores (Opt-in)"
                        description="Optional supplemental DQ scores from a Snowflake table (dbt remains the primary source of truth and is never overwritten)."
                        checked={form.include_dq_scores}
                        onChange={(v) => set('include_dq_scores', v)}
                      />
                      {form.include_dq_scores && (
                        <div className="py-2.5 pl-3">
                          <Field label="DQ Score Table (DB.SCHEMA.TABLE)" hint="e.g. DEV_ENT_AMMAN_DATA.DBT_TEST__AUDIT.DQ_CURRENT_SCORE">
                            <Input
                              value={form.dq_score_table}
                              onChange={(e) => set('dq_score_table', e.target.value)}
                              placeholder="DB.SCHEMA.DQ_CURRENT_SCORE"
                              className="h-9 font-mono text-xs"
                            />
                          </Field>
                        </div>
                      )}
                      <ToggleRow
                        label="Include Query History Lineage"
                        description="Parse CTAS/CREATE VIEW/INSERT/MERGE/UPDATE from ACCOUNT_USAGE.QUERY_HISTORY (uses extra warehouse credits & 45–180m latency). Runs alongside GET_LINEAGE; SELECT * and unqualified columns are resolved from catalog schema."
                        checked={form.include_query_history}
                        onChange={(v) => set('include_query_history', v)}
                      />
                      {form.include_query_history && (
                        <>
                          <div className="grid grid-cols-2 gap-4 py-2.5">
                            <Field label="Lookback (hours)" hint="Default 24; max 720 (30 days).">
                              <Input
                                value={form.query_history_lookback_hours}
                                onChange={(e) => set('query_history_lookback_hours', e.target.value)}
                                inputMode="numeric"
                                className="h-9 w-28"
                              />
                            </Field>
                            <Field label="Shape limit" hint="Max unique query shapes per run (default 1000, max 100000). Repeated shapes are deduped in Snowflake; truncated runs resume from the last processed query on the next Run.">
                              <Input
                                value={form.query_history_limit}
                                onChange={(e) => set('query_history_limit', e.target.value)}
                                inputMode="numeric"
                                className="h-9 w-32"
                              />
                            </Field>
                          </div>
                          <ToggleRow
                            label="Incremental (watermark)"
                            description="Only fetch queries newer than the last completed window instead of re-reading the full lookback on every run."
                            checked={form.query_history_incremental}
                            onChange={(v) => set('query_history_incremental', v)}
                          />
                          <ToggleRow
                            label="Include COPY / UNLOAD queries"
                            description="Off by default: Snowflake stage loads (COPY INTO ... FROM @stage / write_pandas) rarely reference catalog tables and produce thousands of unique shapes with little lineage value."
                            checked={form.query_history_include_copy_unload}
                            onChange={(v) => set('query_history_include_copy_unload', v)}
                          />
                        </>
                      )}
                      <ToggleRow
                        label="Include ACCESS_HISTORY Native Column Lineage"
                        description="Read SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY for native table + column lineage (Enterprise edition+, uses extra credits & latency). Complements SQL parsing."
                        checked={form.include_access_history}
                        onChange={(v) => set('include_access_history', v)}
                      />
                      <ToggleRow
                        label="Include Table Lineage via GET_LINEAGE (EXPENSIVE)"
                        description="Calls SNOWFLAKE.CORE.GET_LINEAGE once per object (UPSTREAM + DOWNSTREAM) inside databases_include. Requires an active warehouse and costs significantly more credits/time than the other lineage sources."
                        checked={form.include_get_lineage}
                        onChange={(v) => set('include_get_lineage', v)}
                      />
                      {form.include_get_lineage && (
                        <>
                          <Field label="GET_LINEAGE Max Distance" hint="1–100; only direct (distance=1) edges are stored.">
                            <Input
                              value={form.get_lineage_max_distance}
                              onChange={(e) => set('get_lineage_max_distance', e.target.value)}
                              inputMode="numeric"
                              className="h-9 w-28"
                            />
                          </Field>
                          <ToggleRow
                            label="Include Column Lineage via GET_LINEAGE (VERY EXPENSIVE)"
                            description="Additionally calls SNOWFLAKE.CORE.GET_LINEAGE per column (object_domain='COLUMN'). Thousands of warehouse calls on a large account — enable only for small scopes."
                            checked={form.include_get_lineage_column}
                            onChange={(v) => set('include_get_lineage_column', v)}
                          />
                        </>
                      )}
                    </div>
                  </SectionCard>

                  {testResult && (
                    <TestResultPanel
                      // Force fresh expansion decision whenever a new test result arrives.
                      key={`${testResult.ok}-${testResult.message}-${testResult.logs?.length ?? 0}`}
                      result={testResult}
                      defaultShowLogs={!testResult.ok}
                    />
                  )}
                </>
              ) : (
                <SectionCard title="dbt Configuration" description="Where dbt FQNs resolve and whether the connector is active.">
                  <div className="space-y-4">
                    <Field label="Target Service" hint="Warehouse service that dbt FQNs resolve to (e.g. amman_snowflake)">
                      <SearchableCombobox
                        value={form.target_service_id}
                        onValueChange={(v) => set('target_service_id', v)}
                        options={targetOptions}
                        placeholder="Select target warehouse service…"
                        ariaLabel="Target service"
                        allowClear
                      />
                    </Field>
                    <div className="divide-y divide-slate-100 dark:divide-slate-800">
                      <ToggleRow
                        label="Service enabled"
                        description="Allow ingestion runs and artifact uploads for this connector."
                        checked={form.is_enabled}
                        onChange={(v) => set('is_enabled', v)}
                      />
                    </div>
                  </div>
                </SectionCard>
              )}
            </div>
          )}
        </div>

        {/* Sticky Footer */}
        {step === 'form' && (
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-slate-200 px-6 py-3.5 dark:border-slate-800">
            <div>
              {form.platform === 'snowflake' && (
                <Button
                  type="button"
                  variant="outline"
                  disabled={testConn.isPending || !form.name.trim() || !form.account.trim() || !form.username.trim()}
                  onClick={() => testConn.mutate()}
                >
                  <Plug className="h-4 w-4" /> {testConn.isPending ? 'Testing…' : 'Test Connection'}
                </Button>
              )}
            </div>
            <div className="flex items-center gap-2">
              <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
              <Button
                type="button"
                disabled={save.isPending || !form.name.trim() || !/^[a-z0-9_$-]+$/.test(form.name.trim().toLowerCase())}
                onClick={() => save.mutate()}
              >
                {save.isPending ? 'Saving…' : editing ? 'Save Changes' : 'Create Service'}
              </Button>
            </div>
          </div>
        )}
      </div>
    </div>
  )
}