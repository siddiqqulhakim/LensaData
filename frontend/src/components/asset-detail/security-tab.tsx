import { useState } from 'react'
import { Link } from 'react-router-dom'
import { AlertTriangle, Search } from 'lucide-react'
import type { AssetSecurityDetail } from '@/api/client'
import { Badge, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { policyKindBadgeClass } from '@/lib/badges'

export function SecurityTab({ security }: { security: { isLoading: boolean; isError: boolean; data?: AssetSecurityDetail } }) {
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
      {(data.open_pii_gaps?.length ?? 0) > 0 && (
        <div className="rounded-lg border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-800 dark:border-rose-900/70 dark:bg-rose-950/30 dark:text-rose-200">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 font-semibold">
              <AlertTriangle className="h-4 w-4 text-rose-600 dark:text-rose-400" />
              {data.open_pii_gaps?.length} unmasked PII column{(data.open_pii_gaps?.length ?? 0) === 1 ? '' : 's'} detected without an active Snowflake Masking Policy
            </div>
            <Link to="/compliance/pii-gaps" className="font-medium underline hover:text-rose-900 dark:hover:text-rose-100">
              Open PII Compliance Radar
            </Link>
          </div>
          <ul className="mt-2 list-disc space-y-1 pl-5">
            {(data.open_pii_gaps ?? []).map((gap) => (
              <li key={gap.id}>
                <span className="font-mono font-semibold">{gap.column_name}</span>{' '}
                <span className="uppercase">({gap.classification_code})</span> — {gap.classification_source === 'propagated' ? 'propagated' : 'manual'}
                {gap.source_asset_fqn && (
                  <>
                    {' '}from{' '}
                    <Link to={`/table/${encodeURIComponent(gap.source_asset_fqn)}/lineage`} className="font-mono underline">
                      {gap.source_asset_fqn}
                    </Link>
                  </>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
        {kpi('Owner Role', data.snowflake_owner_role || '—')}
        {kpi('Secure Object', data.is_secure ? 'Yes' : 'No')}
        {kpi('Masking', data.counts.masking_policy_count)}
        {kpi('Row Access', data.counts.row_access_policy_count)}
        {kpi('Aggregation', data.counts.aggregation_policy_count)}
        {kpi('Grants', data.counts.grant_count)}
      </div>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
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
        <CardHeader className="flex flex-col gap-2 space-y-0 pb-2 sm:flex-row sm:items-center sm:justify-between">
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
