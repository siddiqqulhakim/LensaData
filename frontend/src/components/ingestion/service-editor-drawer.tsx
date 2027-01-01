import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { Plug, UploadCloud, X } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { Service, ServiceCreate, ServicePatch, ServiceTestResult } from '@/api/client'
import { Badge, Button, Input } from '@/components/ui'
import { SearchableCombobox } from '@/components/ui/pickers'
import { PlatformIcon } from '@/components/platform-icon'
import { useToast } from '@/hooks/use-toast'
import { Field, SectionCard, ToggleRow } from '@/components/ingestion/service-editor/form-primitives'
import {
  buildConnectionConfig,
  buildCredentials,
  emptyForm,
  formFromService,
  type ServiceFormState,
} from '@/components/ingestion/service-editor/service-form-types'
import { PowerbiConfigSections } from '@/components/ingestion/service-editor/powerbi-config-sections'
import { SnowflakeConfigSections } from '@/components/ingestion/service-editor/snowflake-config-sections'
import { TestResultPanel } from '@/components/ingestion/service-editor/test-result-panel'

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

  // Reset form state cleanly in an effect whenever the drawer opens or editing target changes.
  useEffect(() => {
    if (!open) return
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
  }, [open, editing])

  const serviceDetail = useQuery({
    queryKey: ['service-detail', editing?.id],
    queryFn: () => api.service(editing!.id),
    enabled: open && Boolean(editing?.id),
    retry: false,
  })
  const credStatus = editing ? (serviceDetail.data?.credentials_configured ?? {}) : {}

  const set = <K extends keyof ServiceFormState>(k: K, v: ServiceFormState[K]) =>
    setForm((f) => ({ ...f, [k]: v }))

  const save = useMutation({
    mutationFn: async () => {
      const hasTargetSupport = form.platform === 'dbt' || form.platform === 'powerbi'
      const payload: ServiceCreate = {
        name: form.name.trim().toLowerCase(),
        display_name: form.display_name.trim() || form.name.trim().toLowerCase(),
        platform: form.platform,
        description: form.description.trim(),
        target_service_id: hasTargetSupport && form.target_service_id ? form.target_service_id : null,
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
        if (hasTargetSupport) {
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
    () => services.filter((s) => s.platform !== 'dbt' && s.platform !== 'powerbi' && s.id !== editing?.id),
    [services, editing],
  )
  const targetOptions = useMemo(
    () => [
      { value: '', label: form.platform === 'powerbi' ? 'None (auto-prefix by datasource platform)' : 'None (standalone dbt service)' },
      ...warehouseOptions.map((s) => ({ value: s.id, label: s.display_name, description: s.name, badge: s.platform })),
    ],
    [warehouseOptions, form.platform],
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
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                {(['snowflake', 'powerbi', 'dbt'] as const).map((p) => (
                  <button
                    key={p}
                    type="button"
                    onClick={() => {
                      setForm((f) => ({
                        ...f,
                        platform: p,
                        name: p === 'snowflake' ? '' : p === 'powerbi' ? 'powerbi_prod' : 'dbt_analytics',
                        display_name: p === 'snowflake' ? '' : p === 'powerbi' ? 'Power BI Production' : 'dbt Analytics',
                      }))
                      setStep('form')
                    }}
                    className="flex flex-col items-start gap-2 rounded-lg border border-slate-200 p-4 text-left transition-colors hover:border-emerald-400 hover:bg-emerald-50/40 dark:border-slate-700 dark:hover:border-emerald-700 dark:hover:bg-emerald-950/20"
                  >
                    <div className="flex items-center gap-2">
                      <PlatformIcon platform={p} className="h-4 w-4" />
                      <span className="font-semibold">
                        {p === 'snowflake' ? 'Snowflake' : p === 'powerbi' ? 'Power BI' : 'dbt'}
                      </span>
                    </div>
                    <span className="text-xs text-slate-500">
                      {p === 'snowflake'
                        ? 'Physical metadata: tables, views, columns, PK/FK, DDL, object tags'
                        : p === 'powerbi'
                          ? 'BI metadata: workspaces, semantic models, reports, dashboards, DAX & lineage'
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

              {/* Identity */}
              <SectionCard title="Identity" description="How this connector is named and described in LensaData.">
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="Name (slug)" hint="Lowercase slug, ^[a-z0-9_$-]+$">
                    <Input
                      value={form.name}
                      disabled={Boolean(editing)}
                      onChange={(e) => set('name', e.target.value.toLowerCase())}
                      placeholder={
                        form.platform === 'snowflake'
                          ? 'snowflake_prod'
                          : form.platform === 'powerbi'
                            ? 'powerbi_prod'
                            : 'dbt_analytics'
                      }
                      className="font-mono text-xs"
                    />
                  </Field>
                  <Field label="Display Name">
                    <Input value={form.display_name} onChange={(e) => set('display_name', e.target.value)} placeholder="Production Snowflake" />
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
                  <SnowflakeConfigSections
                    form={form}
                    set={set}
                    setForm={setForm}
                    isEditing={Boolean(editing)}
                    credStatus={credStatus}
                  />
                  {testResult && (
                    <TestResultPanel
                      key={`${testResult.ok}-${testResult.message}-${testResult.logs?.length ?? 0}`}
                      result={testResult}
                      defaultShowLogs={!testResult.ok}
                    />
                  )}
                </>
              ) : form.platform === 'powerbi' ? (
                <>
                  <PowerbiConfigSections
                    form={form}
                    set={set}
                    isEditing={Boolean(editing)}
                    credStatus={credStatus}
                    targetOptions={targetOptions}
                  />
                  {testResult && (
                    <TestResultPanel
                      key={`${testResult.ok}-${testResult.message}-${testResult.logs?.length ?? 0}`}
                      result={testResult}
                      defaultShowLogs={!testResult.ok}
                    />
                  )}
                </>
              ) : (
                <SectionCard title="dbt Configuration" description="Where dbt FQNs resolve and whether the connector is active.">
                  <div className="space-y-4">
                    <Field label="Target Service" hint="Warehouse service that dbt FQNs resolve to (e.g. snowflake_prod)">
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
              {form.platform === 'powerbi' && (
                <Button
                  type="button"
                  variant="outline"
                  disabled={
                    testConn.isPending ||
                    !form.name.trim() ||
                    (!form.use_env_credentials && (!form.tenant_id.trim() || !form.client_id.trim()))
                  }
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

export default ServiceEditorDrawer
