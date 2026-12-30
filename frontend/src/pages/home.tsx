import { useMemo } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { ArrowRight, Database, ShieldAlert, TriangleAlert } from 'lucide-react'
import { api } from '@/api/client'
import type { CatalogAssetListItem } from '@/api/client'
import { useAuth, useDomainsWithPermission, useHasPermissionAnywhere } from '@/hooks/auth'
import { Badge, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import {
  certificationBadgeClass,
  domainBadgeClass,
  piiBadgeClass,
  qualityStatusBadgeClass,
  requestTypeLabel,
  runStatusBadgeClass,
  typeBadgeClass,
} from '@/lib/badges'

function ProgressBar({ pct }: { pct: number }) {
  const clamped = Math.max(0, Math.min(100, pct))
  const color = clamped >= 80 ? 'bg-emerald-500' : clamped >= 50 ? 'bg-amber-500' : 'bg-rose-500'
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800">
      <div className={`h-full rounded-full ${color}`} style={{ width: `${clamped}%` }} />
    </div>
  )
}

export default function HomePage() {
  const navigate = useNavigate()
  const { me } = useAuth()
  const canRead = useHasPermissionAnywhere('metadata:read')
  const readDomains = useDomainsWithPermission('metadata:read')

  const scorecard = useQuery({ queryKey: ['governance-scorecard'], queryFn: () => api.governanceScorecard(), enabled: canRead, retry: false })
  const actionable = useQuery({
    queryKey: ['dashboard-actionable-approvals'],
    queryFn: () => api.approvals({ actionable_only: true, limit: 5 }),
    enabled: canRead,
    retry: false,
  })
  const assets = useQuery({
    queryKey: ['dashboard-assets-sample'],
    queryFn: () => api.catalogAssets({ limit: 100, sort: 'updated_at' }),
    enabled: canRead,
    retry: false,
  })
  const failedQuality = useQuery({
    queryKey: ['dashboard-quality-fail'],
    queryFn: () => api.qualityAssertions({ status: 'fail', limit: 5 }),
    enabled: canRead,
    retry: false,
  })
  const qualitySummary = useQuery({
    queryKey: ['dashboard-quality-summary'],
    queryFn: () => api.qualitySummary(),
    enabled: canRead,
    retry: false,
  })

  const domainCounts = useMemo(() => {
    const counts: Record<string, number> = {}
    for (const a of assets.data?.assets ?? []) {
      const slug = a.domain_slug ?? 'none'
      counts[slug] = (counts[slug] ?? 0) + 1
    }
    return counts
  }, [assets.data])

  const attention = useMemo(() => {
    const list = (assets.data?.assets ?? []) as CatalogAssetListItem[]
    return list.filter((a) => a.latest_run_status === 'error' || a.latest_run_status === 'fail').slice(0, 6)
  }, [assets.data])

  const hasAttention = attention.length > 0 || (failedQuality.data?.assertions?.length ?? 0) > 0

  const scoreMetrics: Array<{ label: string; value: string; pct: number | null; note: string }> = scorecard.data
    ? [
        { label: 'With Description', value: `${scorecard.data.with_description_pct}%`, pct: scorecard.data.with_description_pct, note: 'Documented assets' },
        { label: 'With Owner', value: `${scorecard.data.with_owner_pct}%`, pct: scorecard.data.with_owner_pct, note: 'Effective owner' },
        { label: 'With Steward', value: `${scorecard.data.with_steward_pct}%`, pct: scorecard.data.with_steward_pct, note: 'Effective steward' },
        { label: 'Verified', value: `${scorecard.data.verified_pct}%`, pct: scorecard.data.verified_pct, note: 'Certified assets' },
        {
          label: 'Avg DQ Score',
          value: qualitySummary.data?.dq_score_avg_pct != null ? `${Math.round(qualitySummary.data.dq_score_avg_pct)}%` : '—',
          pct: qualitySummary.data?.dq_score_avg_pct ?? null,
          note: `${qualitySummary.data?.scored_assets_total ?? 0} scored assets`,
        },
        { label: 'PII Assets', value: String(scorecard.data.pii_assets_count), pct: null, note: 'PII tagged assets' },
        { label: 'Approved Terms', value: String(scorecard.data.approved_terms_count), pct: null, note: 'Active glossary' },
        { label: 'Pending Approvals', value: String(scorecard.data.pending_approvals_count), pct: null, note: 'Awaiting review' },
      ]
    : []

  return (
    <div className="space-y-5">
      {/* Compact greeting */}
      <div>
        <h1 className="text-2xl font-bold tracking-tight">
          {me?.user.display_name ? `Welcome back, ${me.user.display_name.split(' ')[0]}` : 'Dashboard'}
        </h1>
        <p className="text-sm text-slate-500">Governance overview, pending approvals, and assets that need attention.</p>
      </div>

      {/* Governance scorecard */}
      {canRead && scorecard.data && (
        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="text-base">Governance Scorecard</CardTitle>
          </CardHeader>
          <CardContent>
            <div className="grid grid-cols-2 gap-x-4 gap-y-5 sm:grid-cols-4 lg:grid-cols-8">
              {scoreMetrics.map((m) => (
                <div key={m.label} className="flex flex-col">
                  <div className="text-xs text-slate-500">{m.label}</div>
                  <div className="mt-0.5 text-xl font-bold tabular-nums leading-7">{m.value}</div>
                  <div className="mt-1.5 flex h-1.5 items-center">
                    {m.pct !== null ? <ProgressBar pct={m.pct} /> : null}
                  </div>
                  <div className="mt-1.5 text-[11px] text-slate-400">{m.note}</div>
                </div>
              ))}
            </div>
          </CardContent>
        </Card>
      )}

      <div className="grid gap-4 lg:grid-cols-2">
        {/* Actionable approvals */}
        <Card>
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-base">Needs your approval</CardTitle>
            <Link to="/approvals" className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">View all →</Link>
          </CardHeader>
          <CardContent className="px-6 pb-3 pt-0">
            {actionable.isLoading && <p className="py-2 text-sm text-slate-500">Loading…</p>}
            {!actionable.isLoading && (actionable.data?.requests?.length ?? 0) === 0 && (
              <p className="py-2 text-sm text-slate-500">Nothing waiting for your decision.</p>
            )}
            <div className="divide-y divide-slate-100 dark:divide-slate-800">
              {(actionable.data?.requests ?? []).map((r) => (
                <Link
                  key={r.id}
                  to={`/approvals/${r.id}`}
                  className="-mx-2 flex items-center justify-between gap-2 rounded-md px-2 py-2.5 text-sm hover:bg-slate-50 dark:hover:bg-slate-800/50"
                >
                  <div className="min-w-0">
                    <div className="truncate font-medium">{r.target_name || requestTypeLabel(r.request_type)}</div>
                    <div className="truncate text-[11px] text-slate-500">{requestTypeLabel(r.request_type)} · {r.domain_name || r.domain_slug}</div>
                  </div>
                  <ArrowRight className="h-4 w-4 shrink-0 text-slate-400" />
                </Link>
              ))}
            </div>
          </CardContent>
        </Card>

        {/* Attention needed */}
        <Card>
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="flex items-center gap-1.5 text-base">
              <ShieldAlert className="h-4 w-4 text-amber-500" /> Attention Needed
            </CardTitle>
            <Link to="/quality" className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">Quality →</Link>
          </CardHeader>
          <CardContent className="px-6 pb-3 pt-0">
            {!hasAttention && (
              <p className="py-2 text-sm text-slate-500">No failing runs or quality assertions. Nice work!</p>
            )}
            <div className="divide-y divide-slate-100 dark:divide-slate-800">
              {attention.map((a) => (
                <Link key={a.id} to={`/table/${encodeURIComponent(a.fqn || a.asset_key)}/schema`} className="-mx-2 flex items-center justify-between gap-2 rounded-md px-2 py-2.5 text-sm hover:bg-slate-50 dark:hover:bg-slate-800/50">
                  <div className="flex min-w-0 items-center gap-2">
                    <TriangleAlert className="h-4 w-4 shrink-0 text-amber-500" />
                    <span className="truncate font-medium">{a.name}</span>
                  </div>
                  <Badge variant="palette" className={runStatusBadgeClass(a.latest_run_status)}>{a.latest_run_status}</Badge>
                </Link>
              ))}
              {(failedQuality.data?.assertions ?? []).map((q) => (
                <Link key={q.id} to={`/discover/assets/${q.asset_id}`} className="-mx-2 flex items-center justify-between gap-2 rounded-md px-2 py-2.5 text-sm hover:bg-slate-50 dark:hover:bg-slate-800/50">
                  <div className="min-w-0">
                    <div className="truncate font-medium">{q.name}</div>
                    <div className="truncate text-[11px] text-slate-500">{q.asset_name} · {q.assertion_type}</div>
                  </div>
                  <Badge variant="palette" className={qualityStatusBadgeClass('fail')}>fail</Badge>
                </Link>
              ))}
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Domain cards */}
      {readDomains.length > 0 && (
        <div>
          <h2 className="mb-2 text-sm font-semibold text-slate-600 dark:text-slate-300">Your domains</h2>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {readDomains.map((d) => (
              <button
                key={d.domain_id}
                type="button"
                onClick={() => navigate(`/explore?domain=${encodeURIComponent(d.domain_slug)}`)}
                className="rounded-xl border border-slate-200 bg-white p-4 text-left shadow-xs transition-colors hover:border-emerald-400 hover:bg-slate-50 dark:border-slate-800 dark:bg-slate-900 dark:hover:bg-slate-800/50"
              >
                <div className="flex items-center justify-between">
                  <Badge variant="palette" className={domainBadgeClass(d.domain_slug)}>{d.domain_name || d.domain_slug}</Badge>
                  <Database className="h-4 w-4 text-slate-400" />
                </div>
                <div className="mt-2 text-sm font-medium">{d.domain_name}</div>
                <div className="text-xs text-slate-500">{domainCounts[d.domain_slug] ?? 0} assets</div>
              </button>
            ))}
          </div>
        </div>
      )}

      {/* Recently updated assets */}
      {canRead && assets.data && (assets.data.assets.length > 0) && (
        <Card>
          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
            <CardTitle className="text-base">Recently Updated Assets</CardTitle>
            <Link to="/explore" className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400">View all →</Link>
          </CardHeader>
          <CardContent className="flex flex-wrap gap-1.5">
            {assets.data.assets.slice(0, 12).map((a) => (
              <Link
                key={a.id}
                to={`/table/${encodeURIComponent(a.fqn || a.asset_key)}/schema`}
                className="inline-flex items-center gap-1 rounded-full border border-slate-200 bg-white px-2 py-0.5 text-[11px] hover:border-emerald-400 dark:border-slate-700 dark:bg-slate-900"
              >
                <Badge variant="palette" className={`${typeBadgeClass(a.asset_type)} !px-1 !py-0 !text-[9px]`}>{a.asset_type}</Badge>
                <span className="font-medium">{a.name}</span>
                {a.has_pii && <Badge variant="palette" className={`${piiBadgeClass} !px-1 !py-0 !text-[9px]`}>PII</Badge>}
                {a.certification_status && a.certification_status !== 'none' && (
                  <Badge variant="palette" className={`${certificationBadgeClass(a.certification_status)} !px-1 !py-0 !text-[9px]`}>{a.certification_status}</Badge>
                )}
              </Link>
            ))}
          </CardContent>
        </Card>
      )}
    </div>
  )
}