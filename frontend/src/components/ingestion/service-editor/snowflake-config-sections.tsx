import type { Dispatch, SetStateAction } from 'react'
import { Badge, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { Field, SectionCard, ToggleRow } from '@/components/ingestion/service-editor/form-primitives'
import type { ServiceFormState } from '@/components/ingestion/service-editor/service-form-types'

export function SnowflakeConfigSections({
  form,
  set,
  setForm,
  isEditing,
  credStatus,
}: {
  form: ServiceFormState
  set: <K extends keyof ServiceFormState>(k: K, v: ServiceFormState[K]) => void
  setForm: Dispatch<SetStateAction<ServiceFormState>>
  isEditing: boolean
  credStatus: Record<string, boolean>
}) {
  return (
    <>
      {/* Connection & Authentication */}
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
                  isEditing && credStatus.password
                    ? 'Saved encrypted. Leave blank to keep the current password.'
                    : 'Typed here and stored encrypted at rest. Never shown again after saving.'
                }
                badge={
                  isEditing && credStatus.password ? (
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
                  placeholder={isEditing && credStatus.password ? '••••••••  (unchanged)' : 'Enter Snowflake password'}
                  className="font-mono text-xs"
                />
              </Field>
            ) : (
              <div className="grid gap-3">
                <Field
                  label="Private Key (PEM / .p8)"
                  hint="Upload the RSA private key file. Stored encrypted; never shown again after saving."
                  badge={
                    isEditing && credStatus.private_key ? (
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
                    placeholder={isEditing && credStatus.private_key_passphrase ? '••••••••  (unchanged)' : 'Private key passphrase'}
                    className="font-mono text-xs"
                  />
                </Field>
              </div>
            )}
          </div>
        </div>
      </SectionCard>

      {/* Scope Filters */}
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

      {/* Extraction Options */}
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
    </>
  )
}
