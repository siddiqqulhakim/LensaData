import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import { Badge, Input } from '@/components/ui'
import { SearchableCombobox, SelectMenu } from '@/components/ui/pickers'
import { Field, SectionCard, ToggleRow } from '@/components/ingestion/service-editor/form-primitives'
import type { ServiceFormState } from '@/components/ingestion/service-editor/service-form-types'

export function PowerbiConfigSections({
  form,
  set,
  isEditing,
  credStatus,
  targetOptions,
}: {
  form: ServiceFormState
  set: <K extends keyof ServiceFormState>(k: K, v: ServiceFormState[K]) => void
  isEditing: boolean
  credStatus: Record<string, boolean>
  targetOptions: { value: string; label: string; description?: string; badge?: string }[]
}) {
  const envDefaults = useQuery({
    queryKey: ['powerbi-env-defaults'],
    queryFn: api.powerbiEnvDefaults,
    staleTime: 60_000,
    retry: false,
  })
  const envConfigured = Boolean(envDefaults.data?.configured)

  return (
    <>
      {/* Microsoft Entra ID Authentication */}
      <SectionCard
        title="Microsoft Entra ID Authentication"
        description="Service Principal (OAuth2 Client Credentials) used to call Power BI REST / Scanner APIs."
      >
        <div className="space-y-3">
          {envConfigured && (
            <div className="rounded-lg border border-sky-200 bg-sky-50/70 px-3 py-2.5 text-xs dark:border-sky-900 dark:bg-sky-950/30">
              <ToggleRow
                label="Use server Entra ID environment credentials"
                description={`Reuse ${envDefaults.data?.source === 'powerbi_env' ? 'POWERBI_*' : 'OIDC_*'} from server .env (Tenant ${envDefaults.data?.tenant_id?.slice(0, 8)}…, Client ${envDefaults.data?.client_id?.slice(0, 8)}…). Secret stays server-side only.`}
                checked={form.use_env_credentials}
                onChange={(v) => set('use_env_credentials', v)}
              />
            </div>
          )}

          {!form.use_env_credentials && (
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Entra ID Tenant ID" hint="Directory (tenant) UUID from Microsoft Entra ID">
                <Input
                  value={form.tenant_id}
                  onChange={(e) => set('tenant_id', e.target.value)}
                  placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
                  className="font-mono text-xs"
                />
              </Field>
              <Field label="Application (Client) ID" hint="App Registration client UUID">
                <Input
                  value={form.client_id}
                  onChange={(e) => set('client_id', e.target.value)}
                  placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
                  className="font-mono text-xs"
                />
              </Field>
              <div className="sm:col-span-2">
                <Field
                  label="Client Secret"
                  hint={
                    isEditing && credStatus.client_secret
                      ? 'Saved encrypted. Leave blank to keep the current client secret.'
                      : 'Stored AES-256-GCM encrypted at rest. Never returned by the API.'
                  }
                  badge={
                    isEditing && credStatus.client_secret ? (
                      <Badge variant="outline" className="border-emerald-300 text-emerald-700 dark:border-emerald-800 dark:text-emerald-300">
                        Saved
                      </Badge>
                    ) : undefined
                  }
                >
                  <Input
                    type="password"
                    autoComplete="new-password"
                    value={form.client_secret}
                    onChange={(e) => set('client_secret', e.target.value)}
                    placeholder={isEditing && credStatus.client_secret ? '••••••••  (unchanged)' : 'Enter Entra ID client secret'}
                    className="font-mono text-xs"
                  />
                </Field>
              </div>
            </div>
          )}

          <div className="grid gap-3 sm:grid-cols-2">
            <Field
              label="API Mode"
              hint="Admin Scanner API extracts tables, columns, DAX measures, and M expressions for lineage."
            >
              <SelectMenu
                value={form.api_mode}
                onValueChange={(v) => set('api_mode', v as 'auto' | 'scanner' | 'workspace')}
                options={[
                  { value: 'auto', label: 'Auto (Scanner API → Workspace fallback)' },
                  { value: 'scanner', label: 'Admin Scanner API only' },
                  { value: 'workspace', label: 'Workspace REST API only' },
                ]}
              />
            </Field>
            <Field
              label="Target Warehouse Service"
              hint="Optional Snowflake/warehouse service for linking upstream table lineage."
            >
              <SearchableCombobox
                value={form.target_service_id}
                onValueChange={(v) => set('target_service_id', v)}
                options={targetOptions}
                placeholder="Select upstream warehouse service…"
                ariaLabel="Target warehouse service"
                allowClear
              />
            </Field>
          </div>
        </div>
      </SectionCard>

      {/* Workspace Scope Filters */}
      <SectionCard title="Workspace Scope Filters" description="Restrict which Power BI workspaces are ingested.">
        <div className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Workspaces Include" hint="Comma-separated names, IDs, or wildcards (e.g. Finance*, Sales). Empty = all.">
              <Input
                value={form.workspaces_include}
                onChange={(e) => set('workspaces_include', e.target.value)}
                placeholder="Finance, Mining Analytics*"
              />
            </Field>
            <Field label="Workspaces Exclude" hint="Comma-separated names, IDs, or wildcards to skip.">
              <Input
                value={form.workspaces_exclude}
                onChange={(e) => set('workspaces_exclude', e.target.value)}
                placeholder="Sandbox*, Personal*"
              />
            </Field>
          </div>
          <div className="divide-y divide-slate-100 dark:divide-slate-800">
            <ToggleRow
              label="Exclude Personal Workspaces (My Workspace)"
              description="Skip individual users' personal workspaces and scan shared organizational workspaces only."
              checked={form.exclude_personal_workspaces}
              onChange={(v) => set('exclude_personal_workspaces', v)}
            />
          </div>
        </div>
      </SectionCard>

      {/* Metadata & Lineage Extraction */}
      <SectionCard title="Metadata & Lineage Extraction" description="Choose which Power BI artifacts and lineage signals to ingest.">
        <div className="divide-y divide-slate-100 dark:divide-slate-800">
          <ToggleRow
            label="Semantic Models (Datasets)"
            description="Ingest datasets along with their tables, columns, and DAX measures."
            checked={form.include_datasets}
            onChange={(v) => set('include_datasets', v)}
          />
          <ToggleRow
            label="Reports"
            description="Ingest Power BI reports, pages, endorsement details, and web URLs."
            checked={form.include_reports}
            onChange={(v) => set('include_reports', v)}
          />
          <ToggleRow
            label="Dashboards"
            description="Ingest dashboards and tiles with downstream links from reports/datasets."
            checked={form.include_dashboards}
            onChange={(v) => set('include_dashboards', v)}
          />
          <ToggleRow
            label="Dataflows"
            description="Ingest Power BI dataflows and upstream dataflow-to-dataset dependencies."
            checked={form.include_dataflows}
            onChange={(v) => set('include_dataflows', v)}
          />
          <ToggleRow
            label="End-to-End Lineage"
            description="Build lineage from upstream Snowflake/SQL tables → Datasets → Reports → Dashboards (with automatic PII propagation)."
            checked={form.include_lineage}
            onChange={(v) => set('include_lineage', v)}
          />
          <ToggleRow
            label="DAX & Power Query M Expressions"
            description="Capture M queries and DAX measure formulas for SQL/code inspection and upstream table parsing."
            checked={form.include_expressions}
            onChange={(v) => set('include_expressions', v)}
          />
          <ToggleRow
            label="Service enabled"
            description="Allow manual and scheduled Power BI ingestion runs for this connector."
            checked={form.is_enabled}
            onChange={(v) => set('is_enabled', v)}
          />
        </div>
      </SectionCard>
    </>
  )
}
