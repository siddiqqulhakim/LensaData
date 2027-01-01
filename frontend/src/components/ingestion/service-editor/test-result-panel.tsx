import { useState } from 'react'
import { CheckCircle2, ChevronDown, ChevronRight, XCircle } from 'lucide-react'
import type { IngestionRunLogEntry, ServiceTestResult } from '@/api/client'
import { Badge } from '@/components/ui'
import { StructuredLogViewer } from '@/components/ingestion/structured-log-viewer'

const SNOWFLAKE_CAPABILITY_ROWS: { key: string; label: string; help: string }[] = [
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

const POWERBI_CAPABILITY_ROWS: { key: string; label: string; help: string }[] = [
  { key: 'oauth_token_ok', label: 'ENTRA ID OAUTH2', help: 'Service Principal client_credentials token acquired for Power BI API' },
  { key: 'scanner_api_accessible', label: 'ADMIN SCANNER API', help: 'Read-only Admin APIs (/admin/workspaces/modified & getInfo) for full metadata & lineage' },
  { key: 'workspace_api_accessible', label: 'WORKSPACE API', help: 'Standard Workspace REST API (/groups) fallback for assigned workspaces' },
]

function capabilityStatus(value: unknown): 'ok' | 'fail' | 'unknown' {
  if (value === true) return 'ok'
  if (value === false) return 'fail'
  return 'unknown'
}

export function TestResultPanel({
  result,
  defaultShowLogs,
}: {
  result: ServiceTestResult & { capabilities?: Record<string, unknown> }
  defaultShowLogs?: boolean
}) {
  const [showLogs, setShowLogs] = useState(Boolean(defaultShowLogs))
  const caps = result.capabilities ?? {}
  const isPowerbi = caps.platform === 'powerbi' || 'oauth_token_ok' in caps || 'scanner_api_accessible' in caps
  const capabilityRows = isPowerbi ? POWERBI_CAPABILITY_ROWS : SNOWFLAKE_CAPABILITY_ROWS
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
          <div className={`break-words text-sm font-medium ${result.ok ? 'text-emerald-800 dark:text-emerald-200' : 'text-rose-800 dark:text-rose-200'}`}>
            {result.message}
          </div>

          {(result.ok || isPowerbi) && (
            <div className="grid grid-cols-1 gap-x-4 gap-y-1.5 sm:grid-cols-2">
              {capabilityRows.map((row) => {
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

          {Array.isArray(caps.workspaces_found) && (caps.workspaces_found as string[]).length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[10px] font-semibold uppercase tracking-wider text-slate-500">Workspaces found</span>
              {(caps.workspaces_found as string[]).map((w) => (
                <Badge key={w} variant="outline" className="!text-[10px]">{w}</Badge>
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
