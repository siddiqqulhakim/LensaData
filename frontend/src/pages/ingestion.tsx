import { useCallback, useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  FileJson,
  Info,
  Pencil,
  Play,
  Plug,
  Plus,
  RefreshCw,
  Trash2,
  UploadCloud,
  XCircle,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { IngestionRun, Service, ServiceCreate, ServicePatch } from '@/api/client'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { SearchableCombobox, SelectMenu } from '@/components/ui/pickers'
import Modal from '@/components/modal'
import { statusBadgeClass } from '@/lib/badges'
import { useToast } from '@/components/toast'
import { PlatformIcon } from '@/components/platform-icon'
import { ForbiddenPage } from '@/pages/errors'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'
import { formatDateTime, relativeTime } from '@/lib/utils'

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

function bytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

function statusBadge(status: string) {
  return <Badge variant="palette" className={statusBadgeClass(status)}>{status}</Badge>
}

function platformIcon(platform: string) {
  return <PlatformIcon platform={platform} className="h-4 w-4" />
}

const splitList = (raw: string): string[] =>
  raw
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean)

// ---------------------------------------------------------------------------
// DropZone
// ---------------------------------------------------------------------------

function DropZone({
  label,
  required,
  file,
  onPick,
  onClear,
}: {
  label: string
  required: boolean
  file: File | null
  onPick: (f: File | null) => void
  onClear: () => void
}) {
  const inputRef = useRef<HTMLInputElement | null>(null)
  const [dragOver, setDragOver] = useState(false)
  return (
    <div
      onDragOver={(e) => { e.preventDefault(); setDragOver(true) }}
      onDragLeave={() => setDragOver(false)}
      onDrop={(e) => {
        e.preventDefault()
        setDragOver(false)
        const f = e.dataTransfer.files?.[0]
        if (f) onPick(f)
      }}
      className={`relative rounded-lg border-2 border-dashed p-3 transition-colors ${
        dragOver ? 'border-emerald-500 bg-emerald-50/50 dark:bg-emerald-950/20' : file ? 'border-emerald-300 bg-emerald-50/40 dark:border-emerald-800 dark:bg-emerald-950/10' : 'border-slate-300 dark:border-slate-700'
      }`}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <FileJson className="h-4 w-4 text-slate-400" />
          <span className="text-sm font-medium">{label}</span>
          <Badge variant={required ? 'default' : 'outline'} className="!text-[10px]">{required ? 'Required' : 'Optional'}</Badge>
        </div>
        {file && (
          <button type="button" onClick={onClear} aria-label={`Remove ${label}`} className="text-slate-400 hover:text-red-600">
            <Trash2 className="h-4 w-4" />
          </button>
        )}
      </div>
      <input
        ref={inputRef}
        type="file"
        accept=".json,application/json"
        className="hidden"
        onChange={(e) => onPick(e.target.files?.[0] ?? null)}
      />
      <div className="mt-2 flex items-center justify-between gap-2">
        {file ? (
          <span className="truncate text-xs text-slate-600 dark:text-slate-300">{file.name} · {bytes(file.size)}</span>
        ) : (
          <span className="text-xs text-slate-500">Drop a .json file or</span>
        )}
        <Button type="button" size="sm" variant="outline" onClick={() => inputRef.current?.click()}>
          Choose file
        </Button>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------------------
// Service form modal
// ---------------------------------------------------------------------------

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
  password_env: string
  private_key_env: string
  private_key_path_env: string
  private_key_passphrase_env: string
  databases_include: string
  schemas_exclude: string
  tables_exclude: string
  include_views: boolean
  include_ddl: boolean
  include_constraints: boolean
  include_object_tags: boolean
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
  password_env: 'SNOWFLAKE_AMMAN_PASSWORD',
  private_key_env: '',
  private_key_path_env: '',
  private_key_passphrase_env: '',
  databases_include: '',
  schemas_exclude: 'INFORMATION_SCHEMA',
  tables_exclude: '',
  include_views: true,
  include_ddl: true,
  include_constraints: true,
  include_object_tags: true,
}

function formFromService(s: Service): ServiceFormState {
  const cfg = (s.connection_config ?? {}) as Record<string, unknown>
  const str = (k: string) => (typeof cfg[k] === 'string' ? (cfg[k] as string) : '')
  const list = (k: string) => (Array.isArray(cfg[k]) ? (cfg[k] as unknown[]).map(String).join(', ') : '')
  const bool = (k: string, dflt: boolean) => (typeof cfg[k] === 'boolean' ? (cfg[k] as boolean) : dflt)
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
    password_env: str('password_env') || 'SNOWFLAKE_AMMAN_PASSWORD',
    private_key_env: str('private_key_env'),
    private_key_path_env: str('private_key_path_env'),
    private_key_passphrase_env: str('private_key_passphrase_env'),
    databases_include: list('databases_include'),
    schemas_exclude: list('schemas_exclude'),
    tables_exclude: list('tables_exclude'),
    include_views: bool('include_views', true),
    include_ddl: bool('include_ddl', true),
    include_constraints: bool('include_constraints', true),
    include_object_tags: bool('include_object_tags', true),
  }
}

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
  }
  if (f.auth_type === 'password') {
    cfg.password_env = f.password_env.trim()
  } else {
    if (f.private_key_env.trim()) cfg.private_key_env = f.private_key_env.trim()
    if (f.private_key_path_env.trim()) cfg.private_key_path_env = f.private_key_path_env.trim()
    if (f.private_key_passphrase_env.trim()) cfg.private_key_passphrase_env = f.private_key_passphrase_env.trim()
  }
  return cfg
}

function Toggle({ checked, onChange, label }: { checked: boolean; onChange: (v: boolean) => void; label: string }) {
  return (
    <label className="flex cursor-pointer items-center justify-between gap-3 rounded-md border border-slate-200 px-3 py-2 text-xs dark:border-slate-700">
      <span className="font-medium text-slate-600 dark:text-slate-300">{label}</span>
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
    </label>
  )
}

function Field({ label, children, hint }: { label: string; children: React.ReactNode; hint?: string }) {
  return (
    <div>
      <label className="mb-1 block text-[11px] font-semibold uppercase tracking-wider text-slate-500">{label}</label>
      {children}
      {hint && <p className="mt-1 text-[11px] text-slate-400">{hint}</p>}
    </div>
  )
}

function ServiceForm({
  open,
  editing,
  services,
  onClose,
  onSaved,
}: {
  open: boolean
  editing: Service | null
  services: Service[]
  onClose: () => void
  onSaved: () => void
}) {
  const toast = useToast()
  const [step, setStep] = useState<'pick' | 'form'>(editing ? 'form' : 'pick')
  const [form, setForm] = useState<ServiceFormState>(editing ? formFromService(editing) : emptyForm)
  const [testResult, setTestResult] = useState<{ ok: boolean; message: string } | null>(null)
  const [secretStatus, setSecretStatus] = useState<Record<string, boolean>>({})

  // Reset when modal opens with different editing target.
  const lastKey = useRef<string>('__init__')
  const key = `${open ? 'open' : 'closed'}:${editing?.id ?? 'new'}`
  if (key !== lastKey.current) {
    lastKey.current = key
    if (open) {
      setStep(editing ? 'form' : 'pick')
      setForm(editing ? formFromService(editing) : emptyForm)
      setTestResult(null)
      if (editing) {
        void api.service(editing.id).then((s) => setSecretStatus(s.secret_configured ?? {})).catch(() => setSecretStatus({}))
      } else {
        setSecretStatus({})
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
        is_enabled: form.is_enabled,
      }
      if (editing) {
        const patch: ServicePatch = {
          display_name: payload.display_name,
          platform: payload.platform,
          description: payload.description,
          connection_config: payload.connection_config,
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
      if (editing) return api.serviceTest(editing.id)
      // For a new service, save first (server validates config) then test.
      const created = await api.serviceCreate({
        name: form.name.trim().toLowerCase(),
        display_name: form.display_name.trim() || form.name.trim().toLowerCase(),
        platform: form.platform,
        description: form.description.trim(),
        connection_config: buildConnectionConfig(form),
        is_enabled: form.is_enabled,
      })
      return api.serviceTest(created.id)
    },
    onSuccess: (res) => {
      setTestResult({ ok: res.ok, message: res.message })
      if (res.ok) toast.success(res.message)
      else toast.error(res.message)
      onSaved()
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? `${err.status} ${err.message}` : String(err)
      setTestResult({ ok: false, message: msg })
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
    <Modal title={editing ? `Edit Service — ${editing.display_name}` : 'Add Service'} open={open} onClose={onClose}>
      {step === 'pick' ? (
        <div className="space-y-3">
          <p className="text-sm text-slate-500">Choose a connector type.</p>
          <div className="grid grid-cols-2 gap-3">
            {(['snowflake', 'dbt'] as const).map((p) => (
              <button
                key={p}
                type="button"
                onClick={() => {
                  setForm((f) => ({ ...f, platform: p, name: p === 'snowflake' ? '' : 'dbt_amman_platform', display_name: p === 'snowflake' ? '' : 'dbt Amman Platform' }))
                  setStep('form')
                }}
                className="flex flex-col items-start gap-2 rounded-lg border border-slate-200 p-4 text-left transition-colors hover:border-emerald-400 hover:bg-emerald-50/40 dark:border-slate-700 dark:hover:border-emerald-700 dark:hover:bg-emerald-950/20"
              >
                <div className="flex items-center gap-2">{platformIcon(p)}<span className="font-semibold">{p === 'snowflake' ? 'Snowflake' : 'dbt'}</span></div>
                <span className="text-xs text-slate-500">
                  {p === 'snowflake' ? 'Physical metadata: tables, views, columns, PK/FK, DDL, object tags' : 'dbt artifacts (manifest/catalog/run_results) uploaded from the UI'}
                </span>
              </button>
            ))}
          </div>
        </div>
      ) : (
        <div className="space-y-4">
          {!editing && (
            <button type="button" onClick={() => setStep('pick')} className="inline-flex items-center gap-1 text-xs text-slate-500 hover:text-emerald-700">
              ← Change connector ({form.platform})
            </button>
          )}
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Name (lowercase slug)" hint="^[a-z0-9_$-]+$">
              <Input
                value={form.name}
                disabled={Boolean(editing)}
                onChange={(e) => set('name', e.target.value.toLowerCase())}
                placeholder={form.platform === 'snowflake' ? 'amman_snowflake' : 'dbt_amman_platform'}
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

          {form.platform === 'snowflake' ? (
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
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Auth Type">
                  <SelectMenu
                    value={form.auth_type}
                    onValueChange={(v) => set('auth_type', v as 'password' | 'key_pair')}
                    options={[
                      { value: 'password', label: 'Password (via .env)' },
                      { value: 'key_pair', label: 'Key-Pair RSA (via .env)' },
                    ]}
                  />
                </Field>
                {form.auth_type === 'password' ? (
                  <Field label="Password env var name" hint="Only the env var NAME is stored. Value stays in .env.">
                    <div className="flex items-center gap-2">
                      <Input
                        value={form.password_env}
                        onChange={(e) => set('password_env', e.target.value)}
                        placeholder="SNOWFLAKE_AMMAN_PASSWORD"
                        className="font-mono text-xs"
                      />
                      {editing && form.password_env && (
                        <Badge variant="outline" className={secretStatus[form.password_env] ? 'border-emerald-300 text-emerald-700' : 'border-rose-300 text-rose-700'}>
                          {secretStatus[form.password_env] ? 'Configured' : 'Missing'}
                        </Badge>
                      )}
                    </div>
                  </Field>
                ) : (
                  <>
                    <Field label="Private key env var (inline PEM)" hint="PEM or base64-encoded PEM in env.">
                      <Input value={form.private_key_env} onChange={(e) => set('private_key_env', e.target.value)} placeholder="SNOWFLAKE_AMMAN_PRIVATE_KEY" className="font-mono text-xs" />
                    </Field>
                    <Field label="Private key path env var" hint="Path to a PEM file on the worker container.">
                      <Input value={form.private_key_path_env} onChange={(e) => set('private_key_path_env', e.target.value)} placeholder="SNOWFLAKE_AMMAN_PRIVATE_KEY_PATH" className="font-mono text-xs" />
                    </Field>
                    <Field label="Passphrase env var (optional)">
                      <Input value={form.private_key_passphrase_env} onChange={(e) => set('private_key_passphrase_env', e.target.value)} placeholder="SNOWFLAKE_AMMAN_PRIVATE_KEY_PASSPHRASE" className="font-mono text-xs" />
                    </Field>
                  </>
                )}
              </div>
              <div className="grid gap-3 sm:grid-cols-3">
                <Field label="Databases Include" hint="Comma-separated; empty = all non-system">
                  <Input value={form.databases_include} onChange={(e) => set('databases_include', e.target.value)} placeholder="DEV_ENT_AMMAN_DATA" />
                </Field>
                <Field label="Schemas Exclude" hint="Comma-separated, wildcard * supported">
                  <Input value={form.schemas_exclude} onChange={(e) => set('schemas_exclude', e.target.value)} placeholder="INFORMATION_SCHEMA" />
                </Field>
                <Field label="Tables Exclude" hint="Comma-separated, wildcard * supported">
                  <Input value={form.tables_exclude} onChange={(e) => set('tables_exclude', e.target.value)} placeholder="" />
                </Field>
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                <Toggle checked={form.include_views} onChange={(v) => set('include_views', v)} label="Include Views" />
                <Toggle checked={form.include_ddl} onChange={(v) => set('include_ddl', v)} label="Include DDL" />
                <Toggle checked={form.include_constraints} onChange={(v) => set('include_constraints', v)} label="Include PK/FK Constraints" />
                <Toggle checked={form.include_object_tags} onChange={(v) => set('include_object_tags', v)} label="Include Object Tags" />
              </div>
              {testResult && (
                <div className={`flex items-start gap-2 rounded-md border px-3 py-2 text-xs ${testResult.ok ? 'border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-800 dark:bg-emerald-950/30 dark:text-emerald-300' : 'border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-800 dark:bg-rose-950/30 dark:text-rose-300'}`}>
                  {testResult.ok ? <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0" /> : <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />}
                  <span className="break-words">{testResult.message}</span>
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-3">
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
              <Toggle checked={form.is_enabled} onChange={(v) => set('is_enabled', v)} label="Service enabled" />
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-slate-100 pt-3 dark:border-slate-800">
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
                {save.isPending ? 'Saving…' : 'Save Service'}
              </Button>
            </div>
          </div>
        </div>
      )}
    </Modal>
  )
}

// ---------------------------------------------------------------------------
// Quick dbt upload card
// ---------------------------------------------------------------------------

function DbtUploadCard({
  services,
  initialServiceId,
  onUploaded,
}: {
  services: Service[]
  initialServiceId?: string
  onUploaded: () => void
}) {
  const toast = useToast()
  const [manifest, setManifest] = useState<File | null>(null)
  const [catalog, setCatalog] = useState<File | null>(null)
  const [runResults, setRunResults] = useState<File | null>(null)
  const [platform, setPlatform] = useState('snowflake')
  const [serviceName, setServiceName] = useState('')
  const [dbtServiceId, setDbtServiceId] = useState(initialServiceId ?? '')
  const [open, setOpen] = useState(Boolean(initialServiceId))

  const dbtServices = services.filter((s) => s.platform === 'dbt')
  const serviceOptions = useMemo(
    () => [
      { value: '', label: 'No dbt service (use platform / service name)' },
      ...dbtServices.map((s) => ({
        value: s.id,
        label: s.display_name,
        description: s.target_service_name ? `→ ${s.target_service_name}` : s.name,
      })),
    ],
    [dbtServices],
  )
  const selectedDbt = dbtServices.find((s) => s.id === dbtServiceId)
  const resolvedPrefix = selectedDbt?.target_service_name || (serviceName.trim() || (platform === 'snowflake' ? 'amman_snowflake' : platform))

  const upload = useMutation({
    mutationFn: () => {
      const form = new FormData()
      form.append('manifest', manifest!)
      if (catalog) form.append('catalog', catalog)
      if (runResults) form.append('run_results', runResults)
      if (platform) form.append('platform', platform)
      if (dbtServiceId) form.append('service_id', dbtServiceId)
      const svc = serviceName.trim() || (!dbtServiceId && platform === 'snowflake' ? 'amman_snowflake' : '')
      if (svc) form.append('service_name', svc)
      return api.ingestionDbtUpload(form)
    },
    onSuccess: async (res) => {
      toast.success(`Upload accepted — run ${res.run_id.slice(0, 8)}… queued`)
      setManifest(null)
      setCatalog(null)
      setRunResults(null)
      onUploaded()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2 space-y-0 pb-2">
        <CardTitle className="flex items-center gap-2 text-base">
          <UploadCloud className="h-4 w-4 text-emerald-600" /> Upload dbt Artifacts
        </CardTitle>
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className="inline-flex items-center gap-1 text-xs font-medium text-slate-500 hover:text-emerald-700"
        >
          {open ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
          {open ? 'Collapse' : 'Expand upload form'}
        </button>
      </CardHeader>
      {open && (
        <CardContent className="space-y-4">
          <div className="grid gap-3 md:grid-cols-3">
            <DropZone label="manifest.json" required file={manifest} onPick={setManifest} onClear={() => setManifest(null)} />
            <DropZone label="catalog.json" required={false} file={catalog} onPick={setCatalog} onClear={() => setCatalog(null)} />
            <DropZone label="run_results.json" required={false} file={runResults} onPick={setRunResults} onClear={() => setRunResults(null)} />
          </div>
          <div className="flex flex-wrap items-end gap-3">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">dbt Service</label>
              <SearchableCombobox
                value={dbtServiceId}
                onValueChange={setDbtServiceId}
                options={serviceOptions}
                placeholder="Select dbt service…"
                ariaLabel="dbt service"
                className="h-9 w-[240px]"
                allowClear
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Platform</label>
              <SelectMenu
                value={platform}
                onValueChange={setPlatform}
                ariaLabel="Platform"
                className="w-[180px]"
                options={[
                  { value: '', label: 'Auto-detect from manifest' },
                  { value: 'snowflake', label: 'snowflake' },
                  { value: 'postgres', label: 'postgres' },
                  { value: 'bigquery', label: 'bigquery' },
                  { value: 'duckdb', label: 'duckdb' },
                  { value: 'spark', label: 'spark' },
                ]}
              />
            </div>
            {!selectedDbt?.target_service_name && (
              <div>
                <label className="mb-1 block text-xs font-medium text-slate-500" htmlFor="service-name">Service name (FQN prefix)</label>
                <input
                  id="service-name"
                  value={serviceName}
                  onChange={(e) => setServiceName(e.target.value.toLowerCase())}
                  placeholder={platform === 'snowflake' ? 'amman_snowflake (default)' : 'defaults to platform'}
                  className="h-9 w-56 rounded-md border border-slate-200 bg-white px-2 text-sm dark:border-slate-700 dark:bg-slate-900"
                />
              </div>
            )}
            <Button disabled={!manifest || upload.isPending} onClick={() => upload.mutate()}>
              <UploadCloud className="h-4 w-4" /> {upload.isPending ? 'Uploading…' : 'Start dbt Ingestion'}
            </Button>
            <span className="pb-2 text-xs text-slate-500">
              FQN prefix: <span className="font-mono text-slate-700 dark:text-slate-300">{resolvedPrefix}</span>
            </span>
          </div>
          {upload.isError && (
            <p className="text-sm text-rose-600">
              {upload.error instanceof ApiError ? `${upload.error.status} ${upload.error.message}` : String(upload.error)}
            </p>
          )}
        </CardContent>
      )}
    </Card>
  )
}

// ---------------------------------------------------------------------------
// Runs tab
// ---------------------------------------------------------------------------

function formatDuration(startedAt?: string | null, finishedAt?: string | null): string {
  if (!startedAt || !finishedAt) return '—'
  const ms = new Date(finishedAt).getTime() - new Date(startedAt).getTime()
  if (!Number.isFinite(ms) || ms < 0) return '—'
  if (ms < 1000) return `${ms} ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`
  const m = Math.floor(ms / 60_000)
  const s = Math.round((ms % 60_000) / 1000)
  return `${m}m ${s}s`
}

function RunRow({ run }: { run: IngestionRun }) {
  const [open, setOpen] = useState(false)
  const warnings = (run.warnings ?? []) as string[]
  const icon =
    run.status === 'completed' ? <CheckCircle2 className="h-4 w-4 text-emerald-600" /> :
    run.status === 'failed' ? <XCircle className="h-4 w-4 text-red-500" /> :
    run.status === 'partial' ? <Info className="h-4 w-4 text-amber-500" /> :
    <Clock className="h-4 w-4 text-slate-400" />
  const hasDetail = warnings.length > 0 || Boolean(run.error_message)
  return (
    <>
      <tr className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
        <td className="px-3 py-2.5">
          {hasDetail ? (
            <button type="button" onClick={() => setOpen((v) => !v)} aria-label="Toggle run details" className="rounded p-0.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800">
              {open ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
            </button>
          ) : <span className="inline-block w-4" />}
        </td>
        <td className="px-3 py-2.5">
          <div className="flex items-center gap-1.5">
            {icon}
            <div className="min-w-0">
              <div className="truncate text-xs font-medium">{run.service_name ?? run.source_type}</div>
              <div className="truncate font-mono text-[10px] text-slate-400" title={run.run_id}>{run.run_id}</div>
            </div>
          </div>
        </td>
        <td className="px-3 py-2.5"><Badge variant="secondary">{run.source_type}</Badge></td>
        <td className="px-3 py-2.5">{statusBadge(run.status)}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">{run.assets_upserted}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">{run.assets_enriched ?? 0}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">{run.assets_stale ?? 0}</td>
        <td className="px-3 py-2.5 text-right tabular-nums">{run.edges_upserted}</td>
        <td className="px-3 py-2.5 text-xs text-slate-500" title={run.started_at ? formatDateTime(run.started_at) : ''}>
          {run.started_at ? relativeTime(run.started_at) : '—'}
        </td>
        <td className="px-3 py-2.5 text-right text-xs tabular-nums text-slate-500">{formatDuration(run.started_at, run.finished_at)}</td>
        <td className="px-3 py-2.5 text-xs text-slate-500">{run.uploaded_by_name ?? '—'}</td>
      </tr>
      {open && hasDetail && (
        <tr className="border-b border-slate-100 bg-slate-50/60 dark:border-slate-800/70 dark:bg-slate-900/40">
          <td />
          <td colSpan={10} className="px-3 py-2.5">
            {run.error_message && (
              <div className="mb-1.5 text-xs text-rose-600 dark:text-rose-400">
                <span className="font-semibold">Error:</span> {run.error_message}
              </div>
            )}
            {warnings.length > 0 && (
              <div className="text-xs text-amber-700 dark:text-amber-400">
                <div className="font-semibold">Warnings ({warnings.length})</div>
                <ul className="mt-1 list-disc space-y-0.5 pl-4">
                  {warnings.map((w, i) => <li key={i} className="break-words">{w}</li>)}
                </ul>
              </div>
            )}
          </td>
        </tr>
      )}
    </>
  )
}

function RunsTab({ canRun, services }: { canRun: boolean; services: Service[] }) {
  const queryClient = useQueryClient()
  const [serviceFilter, setServiceFilter] = useState('')
  const [statusFilter, setStatusFilter] = useState('')
  const runs = useQuery({
    queryKey: ['ingestion-runs', serviceFilter, statusFilter],
    queryFn: () => api.ingestionRuns({ limit: 50, service_id: serviceFilter || undefined, status: statusFilter || undefined }),
    enabled: canRun,
    retry: false,
    refetchInterval: (query) => {
      const data = query.state.data
      const active = data?.runs?.some((r) => r.status === 'queued' || r.status === 'running')
      return active ? 3000 : false
    },
  })
  const refresh = useCallback(() => { void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] }) }, [queryClient])
  const allRuns = runs.data?.runs ?? []
  const serviceOptions = useMemo(
    () => [
      { value: '', label: 'All services' },
      ...services.map((s) => ({ value: s.id, label: s.display_name, description: s.name })),
    ],
    [services],
  )

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2 space-y-0 pb-3">
        <CardTitle className="text-base">Run History</CardTitle>
        <div className="flex flex-wrap items-center gap-2">
          <SearchableCombobox
            value={serviceFilter}
            onValueChange={setServiceFilter}
            options={serviceOptions}
            placeholder="All services"
            ariaLabel="Filter by service"
            className="h-9 w-[200px]"
            allowClear
          />
          <SelectMenu
            value={statusFilter}
            onValueChange={setStatusFilter}
            ariaLabel="Filter by status"
            className="w-[150px]"
            options={[
              { value: '', label: 'All statuses' },
              { value: 'queued', label: 'queued' },
              { value: 'running', label: 'running' },
              { value: 'completed', label: 'completed' },
              { value: 'partial', label: 'partial' },
              { value: 'failed', label: 'failed' },
            ]}
          />
          <Button size="sm" variant="outline" onClick={refresh}><RefreshCw className="h-3.5 w-3.5" /> Refresh</Button>
        </div>
      </CardHeader>
      <CardContent className="p-0">
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead className="border-b border-slate-200 bg-slate-50 text-left text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
              <tr>
                <th className="w-8 px-3 py-2.5" />
                <th className="px-3 py-2.5 font-medium">Service / Run</th>
                <th className="px-3 py-2.5 font-medium">Source</th>
                <th className="px-3 py-2.5 font-medium">Status</th>
                <th className="px-3 py-2.5 text-right font-medium">Upserted</th>
                <th className="px-3 py-2.5 text-right font-medium">Enriched</th>
                <th className="px-3 py-2.5 text-right font-medium">Stale</th>
                <th className="px-3 py-2.5 text-right font-medium">Edges</th>
                <th className="px-3 py-2.5 font-medium">Started</th>
                <th className="px-3 py-2.5 text-right font-medium">Duration</th>
                <th className="px-3 py-2.5 font-medium">Triggered By</th>
              </tr>
            </thead>
            <tbody>
              {runs.isLoading && <tr><td colSpan={10} className="px-4 py-8 text-center text-slate-500">Loading runs…</td></tr>}
              {!runs.isLoading && allRuns.length === 0 && (
                <tr>
                  <td colSpan={11} className="px-4 py-12 text-center">
                    <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No ingestion runs yet</div>
                    <div className="mt-1 text-xs text-slate-500">Run a Snowflake service or upload dbt artifacts to get started.</div>
                  </td>
                </tr>
              )}
              {allRuns.map((r) => <RunRow key={r.id} run={r} />)}
            </tbody>
          </table>
        </div>
      </CardContent>
    </Card>
  )
}

// ---------------------------------------------------------------------------
// Services tab
// ---------------------------------------------------------------------------

function ServicesTab({
  services,
  isLoading,
  canRun,
  onEdit,
  onChanged,
  onUpload,
}: {
  services: Service[]
  isLoading: boolean
  canRun: boolean
  onEdit: (s: Service) => void
  onChanged: () => void
  onUpload: (s: Service) => void
}) {
  const toast = useToast()
  const queryClient = useQueryClient()
  const [testingId, setTestingId] = useState<string | null>(null)
  const [runningId, setRunningId] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Service | null>(null)

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
    onChanged()
  }

  const testMutation = useMutation({
    mutationFn: (id: string) => api.serviceTest(id),
    onMutate: (id) => setTestingId(id),
    onSuccess: (res) => {
      if (res.ok) toast.success(res.message)
      else toast.error(res.message)
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => { setTestingId(null); invalidate() },
  })

  const runMutation = useMutation({
    mutationFn: (id: string) => api.serviceRun(id),
    onMutate: (id) => setRunningId(id),
    onSuccess: (res) => {
      toast.success(`Snowflake run queued — ${res.run_id.slice(0, 12)}…`)
      invalidate()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => setRunningId(null),
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.serviceDelete(id),
    onSuccess: () => { toast.success('Service deleted'); setDeleteTarget(null); invalidate() },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  return (
    <>
      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Service</th>
                  <th className="px-4 py-2.5 font-medium">Platform</th>
                  <th className="px-4 py-2.5 font-medium">Target</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 text-right font-medium">Assets</th>
                  <th className="px-4 py-2.5 font-medium">Last Test</th>
                  <th className="px-4 py-2.5 font-medium">Last Run</th>
                  <th className="px-4 py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody>
                {isLoading && <tr><td colSpan={8} className="px-4 py-8 text-center text-slate-500">Loading services…</td></tr>}
                {!isLoading && services.length === 0 && (
                  <tr>
                    <td colSpan={8} className="px-4 py-12 text-center">
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No services yet</div>
                      <div className="mt-1 text-xs text-slate-500">Click “+ Add Service” to register a Snowflake or dbt connector.</div>
                    </td>
                  </tr>
                )}
                {services.map((s) => (
                  <tr key={s.id} className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
                    <td className="px-4 py-3">
                      <div className="min-w-0">
                        <div className="truncate font-medium">{s.display_name}</div>
                        <div className="truncate font-mono text-[11px] text-slate-500">{s.name}</div>
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <span className="inline-flex items-center gap-1.5 text-xs font-medium capitalize">
                        {platformIcon(s.platform)} {s.platform}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-xs text-slate-500">
                      {s.target_service_name ? (
                        <span className="inline-flex items-center gap-1 font-mono">
                          → <PlatformIcon platform={services.find((x) => x.id === s.target_service_id)?.platform ?? 'snowflake'} className="h-3.5 w-3.5" />
                          {s.target_service_name}
                        </span>
                      ) : '—'}
                    </td>
                    <td className="px-4 py-3">
                      <Badge variant="palette" className={s.is_enabled ? statusBadgeClass('enabled') : statusBadgeClass('disabled')}>
                        {s.is_enabled ? 'enabled' : 'disabled'}
                      </Badge>
                    </td>
                    <td className="px-4 py-3 text-right tabular-nums">{s.asset_count}</td>
                    <td className="px-4 py-3">
                      {s.last_test_status ? (
                        <div title={s.last_test_message ?? ''} className="flex flex-col gap-0.5">
                          <Badge variant="palette" className={s.last_test_status === 'ok' ? statusBadgeClass('success') : statusBadgeClass('fail')}>
                            {s.last_test_status}
                          </Badge>
                          <span className="text-[10px] text-slate-400" title={s.last_tested_at ? formatDateTime(s.last_tested_at) : ''}>
                            {s.last_tested_at ? relativeTime(s.last_tested_at) : ''}
                          </span>
                        </div>
                      ) : <span className="text-xs text-slate-400">—</span>}
                    </td>
                    <td className="px-4 py-3">
                      {s.last_run_status ? (
                        <div className="flex flex-col gap-0.5">
                          {statusBadge(s.last_run_status)}
                          <span className="text-[10px] text-slate-400" title={s.last_run_at ? formatDateTime(s.last_run_at) : ''}>
                            {s.last_run_at ? relativeTime(s.last_run_at) : ''}
                          </span>
                        </div>
                      ) : <span className="text-xs text-slate-400">—</span>}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap items-center justify-end gap-1">
                        {s.platform === 'snowflake' && canRun && (
                          <>
                            <Button size="sm" variant="outline" disabled={testingId === s.id} onClick={() => testMutation.mutate(s.id)}>
                              <Plug className="h-3.5 w-3.5" /> {testingId === s.id ? 'Testing…' : 'Test Connection'}
                            </Button>
                            <Button size="sm" disabled={runningId === s.id || !s.is_enabled} onClick={() => runMutation.mutate(s.id)}>
                              <Play className="h-3.5 w-3.5" /> {runningId === s.id ? 'Running…' : 'Run Now'}
                            </Button>
                          </>
                        )}
                        {s.platform === 'dbt' && (
                          <Button size="sm" variant="outline" onClick={() => onUpload(s)}>
                            <UploadCloud className="h-3.5 w-3.5" /> Upload Artifacts
                          </Button>
                        )}
                        {canRun && (
                          <>
                            <Button size="sm" variant="ghost" onClick={() => onEdit(s)} aria-label={`Edit ${s.name}`}>
                              <Pencil className="h-3.5 w-3.5" />
                            </Button>
                            <Button size="sm" variant="ghost" className="text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:hover:bg-rose-950/30" onClick={() => setDeleteTarget(s)} aria-label={`Delete ${s.name}`}>
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
      <Modal title={`Delete Service — ${deleteTarget?.display_name ?? ''}`} open={Boolean(deleteTarget)} onClose={() => setDeleteTarget(null)}>
        <div className="space-y-3 text-sm">
          <p>
            Are you sure you want to delete <span className="font-medium">{deleteTarget?.display_name}</span>?
          </p>
          <p className="text-xs text-slate-500">
            Catalog assets ingested by this service remain in the catalog but lose their service link (`service_id = NULL`).
            Services referenced as a target by a dbt service cannot be deleted.
          </p>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={deleteMutation.isPending || !deleteTarget}
              onClick={() => deleteTarget && deleteMutation.mutate(deleteTarget.id)}
            >
              {deleteMutation.isPending ? 'Deleting…' : 'Delete Service'}
            </Button>
          </div>
        </div>
      </Modal>
    </>
  )
}

// ---------------------------------------------------------------------------
// Page
// ---------------------------------------------------------------------------

export default function IngestionPage() {
  const queryClient = useQueryClient()
  const canRun = usePermission('ingestion:run')
  const canAdmin = usePermission('admin:manage')
  const canAnywhere = useHasPermissionAnywhere('ingestion:run')
  const canManage = canRun || canAdmin || canAnywhere
  const [tab, setTab] = useState<'services' | 'runs'>('services')
  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<Service | null>(null)
  const [uploadServiceId, setUploadServiceId] = useState('')

  const services = useQuery({
    queryKey: ['services'],
    queryFn: () => api.services(),
    enabled: canManage,
    retry: false,
  })
  const serviceList = services.data?.services ?? []

  const refreshAll = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
  }, [queryClient])

  if (!canManage) return <ForbiddenPage />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <Plug className="h-6 w-6 text-emerald-600" /> Ingestion
          </h1>
          <p className="text-sm text-slate-500">Manage connectors (services) and monitor ingestion runs.</p>
        </div>
        {canRun && (
          <Button onClick={() => { setEditing(null); setFormOpen(true) }}>
            <Plus className="h-4 w-4" /> Add Service
          </Button>
        )}
      </div>

      <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-1 dark:border-slate-700 dark:bg-slate-900">
        {(['services', 'runs'] as const).map((t) => (
          <button
            key={t}
            type="button"
            onClick={() => setTab(t)}
            className={`rounded-md px-4 py-1.5 text-sm font-medium capitalize transition-colors ${
              tab === t ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100' : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
            }`}
          >
            {t === 'services' ? `Services (${serviceList.length})` : 'Runs'}
          </button>
        ))}
      </div>

      {tab === 'services' && (
        <>
          <ServicesTab
            services={serviceList}
            isLoading={services.isLoading}
            canRun={canRun || canAdmin}
            onEdit={(s) => { setEditing(s); setFormOpen(true) }}
            onChanged={refreshAll}
            onUpload={(s) => setUploadServiceId(s.id)}
          />
          <DbtUploadCard
            services={serviceList}
            initialServiceId={uploadServiceId}
            onUploaded={refreshAll}
          />
        </>
      )}
      {tab === 'runs' && <RunsTab canRun={canRun || canAdmin} services={serviceList} />}

      <ServiceForm
        open={formOpen}
        editing={editing}
        services={serviceList}
        onClose={() => { setFormOpen(false); setEditing(null) }}
        onSaved={refreshAll}
      />
    </div>
  )
}