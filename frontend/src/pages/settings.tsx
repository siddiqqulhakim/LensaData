import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, AlertTriangle, CheckCircle2, Play, RefreshCw, Server, Sparkles, Trash2, UploadCloud } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { NAV_PERMS, useAuth, useHasAnyPermission } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import Modal from '@/components/modal'
import { AuditLogsTab } from '@/components/settings/audit-logs-tab'
import { RolesPermissionsTab } from '@/components/settings/roles-permissions-tab'
import SettingsUsersPage from '@/pages/settings-users'
import { domainBadgeClass, statusBadgeClass } from '@/lib/badges'
import { useToast } from '@/hooks/use-toast'
import { ForbiddenPage } from '@/pages/errors'

type SettingsTab = 'overview' | 'users' | 'rbac' | 'audit' | 'diagnostics' | 'application'

export default function SettingsPage() {
  const canUsers = useHasAnyPermission(NAV_PERMS.settingsUsers)
  const canRoles = useHasAnyPermission(NAV_PERMS.settingsRoles)
  const canManageRoles = useHasAnyPermission(['roles:manage', 'admin:manage'])
  const canAudit = useHasAnyPermission(NAV_PERMS.settingsAudit)
  const canAdminManage = useHasAnyPermission(['admin:manage'])
  const canDiagnostics = useHasAnyPermission(NAV_PERMS.settingsDiagnostics)
  const canApplication = useHasAnyPermission(NAV_PERMS.settingsApplication)
  const canIngest = useHasAnyPermission(NAV_PERMS.ingestion)
  const canDomains = useHasAnyPermission(NAV_PERMS.domains)
  const canAnySettings = useHasAnyPermission(NAV_PERMS.settings)

  const { me } = useAuth()
  const toast = useToast()
  const queryClient = useQueryClient()
  const [searchParams, setSearchParams] = useSearchParams()
  const [nukeOpen, setNukeOpen] = useState(false)
  const [nukeConfirm, setNukeConfirm] = useState('')
  const [lastJobId, setLastJobId] = useState<number | null>(null)
  const [pingError, setPingError] = useState<string | null>(null)

  const overview = useQuery({ queryKey: ['admin-overview'], queryFn: api.adminOverview, enabled: canAudit })
  const roles = useQuery({ queryKey: ['admin-roles'], queryFn: api.adminRoles, enabled: canRoles })
  const perms = useQuery({ queryKey: ['admin-permissions'], queryFn: api.adminPermissions, enabled: canRoles })
  const health = useQuery({
    queryKey: ['healthz'],
    queryFn: async () => {
      const res = await fetch('/healthz')
      return res.json() as Promise<{ status: string }>
    },
    enabled: canAudit || canDiagnostics,
    refetchInterval: 15_000,
  })
  const ping = useMutation({
    mutationFn: api.ping,
    onSuccess: (res) => {
      setLastJobId(res.job_id)
      setPingError(null)
      toast.success(`Ping job enqueued — job_id ${res.job_id}`)
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? `${err.status} ${err.code}: ${err.message}` : (err as Error).message
      setPingError(msg)
      toast.error(msg)
    },
  })
  const embeddingsStatus = useQuery({
    queryKey: ['admin-embeddings-status'],
    queryFn: api.adminEmbeddingsStatus,
    enabled: canAudit || canDiagnostics,
    refetchInterval: (q) => (q.state.data?.active_job ? 2500 : 30_000),
    retry: false,
  })
  const embeddingsBackfill = useMutation({
    mutationFn: (entityType?: string) => api.adminEmbeddingsBackfill(entityType),
    onSuccess: (res) => {
      toast.success(`Vector backfill enqueued (${res.entity_type}) — job_id ${res.job_id}`)
      void queryClient.invalidateQueries({ queryKey: ['admin-embeddings-status'] })
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? `${err.status} ${err.message}` : String(err)
      toast.error(msg)
      void queryClient.invalidateQueries({ queryKey: ['admin-embeddings-status'] })
    },
  })
  const activeEmbedJob = embeddingsStatus.data?.active_job ?? null
  const lastEmbedJob = embeddingsStatus.data?.last_job ?? null
  const isBackfillActive = Boolean(activeEmbedJob) || embeddingsBackfill.isPending

  const nuke = useMutation({
    mutationFn: () => api.adminNuke(nukeConfirm.trim()),
    onSuccess: (res) => {
      const total = Object.values(res.deleted ?? {}).reduce((a, b) => a + b, 0)
      toast.success(`Nuke complete — ${total} rows deleted. Kept admin bootstrap.`)
      setNukeOpen(false)
      setNukeConfirm('')
      void queryClient.invalidateQueries()
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? `${err.status} ${err.message}` : String(err)
      toast.error(msg)
    },
  })

  if (!canAnySettings) return <ForbiddenPage />

  const tabs: [SettingsTab, string][] = []
  if (canAudit) tabs.push(['overview', 'Overview'])
  if (canUsers) tabs.push(['users', 'Users'])
  if (canRoles) tabs.push(['rbac', 'Roles & Permissions'])
  if (canAudit) tabs.push(['audit', 'Audit Logs'])
  if (canDiagnostics) tabs.push(['diagnostics', 'Diagnostics'])
  if (canApplication) tabs.push(['application', 'Application'])

  const requestedTab = searchParams.get('tab') as SettingsTab | null
  const activeTab: SettingsTab =
    requestedTab && tabs.some(([k]) => k === requestedTab)
      ? requestedTab
      : (tabs[0]?.[0] ?? 'overview')

  const selectTab = (next: SettingsTab) => {
    const nextParams = new URLSearchParams(searchParams)
    if (next === tabs[0]?.[0]) nextParams.delete('tab')
    else nextParams.set('tab', next)
    setSearchParams(nextParams, { replace: true })
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Settings</h1>
          <p className="text-sm text-slate-500">General settings, user management, roles &amp; permissions, audit logs, and diagnostics.</p>
        </div>
        <div className="flex flex-wrap gap-2">
          {canDomains && (
            <Link to="/domains">
              <Button variant="outline">Manage Domains</Button>
            </Link>
          )}
          {canIngest && (
            <Link to="/settings/ingestion">
              <Button><UploadCloud className="h-4 w-4" /> Ingestion</Button>
            </Link>
          )}
        </div>
      </div>

      <div className="flex gap-1 overflow-x-auto border-b border-slate-200 dark:border-slate-800">
        {tabs.map(([key, label]) => (
          <button
            key={key}
            type="button"
            onClick={() => selectTab(key)}
            className={`whitespace-nowrap border-b-2 px-3 py-2 text-sm font-medium transition-colors ${
              activeTab === key ? 'border-emerald-600 text-emerald-700 dark:text-emerald-400' : 'border-transparent text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
            }`}
          >
            {label}
          </button>
        ))}
      </div>

      {activeTab === 'overview' && (
        <div className="space-y-5">
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-6">
            {[
              ['Users', overview.data?.users_count],
              ['Roles', overview.data?.roles_count],
              ['Domains', overview.data?.domains_count],
              ['Permissions', overview.data?.permissions_count],
              ['Environment', overview.data?.environment],
            ].map(([label, value]) => (
              <Card key={String(label)}>
                <CardHeader className="pb-2"><CardTitle className="text-xs font-medium text-slate-500">{label}</CardTitle></CardHeader>
                <CardContent><div className="text-xl font-bold tabular-nums">{value ?? '…'}</div></CardContent>
              </Card>
            ))}
            <Card>
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                <CardTitle className="text-xs font-medium text-slate-500">API health</CardTitle>
                <Activity className="h-4 w-4 text-slate-400" />
              </CardHeader>
              <CardContent>
                <div className="flex items-center gap-2 text-xl font-bold">
                  {health.isLoading ? '…' : health.data?.status === 'ok' ? 'OK' : 'DOWN'}
                  {health.data?.status === 'ok' && <CheckCircle2 className="h-4 w-4 text-emerald-600" />}
                </div>
              </CardContent>
            </Card>
          </div>

          <Card>
            <CardHeader><CardTitle className="text-base">Your access</CardTitle></CardHeader>
            <CardContent className="space-y-3">
              <div className="flex flex-wrap items-center gap-2 text-sm">
                <span className="text-slate-500">Effective permissions</span>
                <Badge variant="palette" className={statusBadgeClass('approved')}>{me?.permissions.length ?? 0} global</Badge>
                <span className="text-xs text-slate-500">{me?.roles.length ? me.roles.join(', ') : 'No role bindings (default-deny)'}</span>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {!me?.role_bindings.length && <span className="text-xs text-slate-500">No bindings — default-deny.</span>}
                {me?.role_bindings.map((b, i) => (
                  <Badge key={i} variant="palette" className={domainBadgeClass(b.domain_slug)}>
                    {b.role}{b.domain_slug ? ` @ ${b.domain_name || b.domain_slug}` : ' · global'}
                  </Badge>
                ))}
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === 'users' && <SettingsUsersPage embedded />}

      {activeTab === 'rbac' && (
        <RolesPermissionsTab
          roles={roles.data?.roles ?? []}
          permissions={perms.data?.permissions ?? []}
          isLoading={roles.isLoading || perms.isLoading}
          canManage={canManageRoles}
        />
      )}

      {activeTab === 'audit' && <AuditLogsTab />}

      {activeTab === 'diagnostics' && (
        <div className="space-y-5">
          <div className="grid gap-4 md:grid-cols-2">
            <Card>
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                <CardTitle className="text-sm font-medium">API health</CardTitle>
                <Activity className="h-4 w-4 text-slate-400" />
              </CardHeader>
              <CardContent>
                <div className="flex items-center gap-2 text-xl font-bold">
                  {health.isLoading ? '…' : health.data?.status === 'ok' ? 'OK' : 'DOWN'}
                  {health.data?.status === 'ok' && <CheckCircle2 className="h-4 w-4 text-emerald-600" />}
                </div>
                <p className="text-xs text-slate-500">GET /healthz via Nginx proxy</p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                <CardTitle className="text-sm font-medium">Effective permissions</CardTitle>
                <Server className="h-4 w-4 text-slate-400" />
              </CardHeader>
              <CardContent>
                <div className="text-xl font-bold">{me?.permissions.length ?? 0} global</div>
                <p className="text-xs text-slate-500">{me?.roles.length ? me.roles.join(', ') : 'No role bindings (default-deny)'}</p>
              </CardContent>
            </Card>
          </div>

          <Card>
            <CardHeader><CardTitle className="text-base">River Ping Job</CardTitle></CardHeader>
            <CardContent className="space-y-3">
              <p className="text-sm text-slate-500">
                Insert a dummy <code className="rounded bg-slate-100 px-1 dark:bg-slate-800">ping</code> job into River
                (Browser → Nginx → Go API → River → Postgres → Go Job Worker).
              </p>
              <div className="flex flex-wrap items-center gap-3">
                <Button disabled={!canDiagnostics || ping.isPending} onClick={() => ping.mutate()}>
                  <Play className="h-4 w-4" />
                  {ping.isPending ? 'Enqueuing…' : 'Test Ping Job'}
                </Button>
                {!canDiagnostics && <span className="text-xs text-slate-500">Your role does not include <code>diagnostics:run</code>.</span>}
                {lastJobId !== null && <span className="text-xs text-emerald-700 dark:text-emerald-400">Last enqueued job_id: <code className="font-mono font-semibold">{lastJobId}</code></span>}
                {pingError && <span className="text-xs text-rose-600">{pingError}</span>}
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
              <CardTitle className="flex items-center gap-2 text-base">
                <Sparkles className="h-4 w-4 text-emerald-600" /> Local Vector Embeddings (ParadeDB pgvector)
              </CardTitle>
              <div className="flex items-center gap-2">
                {embeddingsStatus.data && (
                  <Badge variant="palette" className={statusBadgeClass(embeddingsStatus.data.enabled ? 'approved' : 'deprecated')}>
                    {embeddingsStatus.data.enabled ? 'Enabled' : 'Disabled'}
                  </Badge>
                )}
                {canAdminManage && embeddingsStatus.data?.enabled && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={isBackfillActive}
                    onClick={() => embeddingsBackfill.mutate('all')}
                  >
                    <RefreshCw className={`h-3.5 w-3.5 ${isBackfillActive ? 'animate-spin' : ''}`} />
                    {embeddingsBackfill.isPending
                      ? 'Enqueuing…'
                      : activeEmbedJob
                        ? `Running (Job #${activeEmbedJob.job_id})…`
                        : 'Run Backfill'}
                  </Button>
                )}
              </div>
            </CardHeader>
            <CardContent className="space-y-3">
              <p className="text-xs text-slate-500">
                100% local CPU embedding model:{' '}
                <code className="rounded bg-slate-100 px-1.5 py-0.5 font-mono dark:bg-slate-800">
                  {embeddingsStatus.data?.model ?? 'sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2'}
                </code>{' '}
                (zero external AI API calls).
              </p>
              {activeEmbedJob && (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-emerald-200 bg-emerald-50/70 px-3 py-2 text-xs text-emerald-900 dark:border-emerald-900/70 dark:bg-emerald-950/30 dark:text-emerald-200">
                  <div className="flex items-center gap-2">
                    <RefreshCw className="h-3.5 w-3.5 animate-spin text-emerald-600 dark:text-emerald-400" />
                    <span className="font-medium">
                      Backfill {activeEmbedJob.state} · Job #{activeEmbedJob.job_id} ({activeEmbedJob.entity_type})
                    </span>
                  </div>
                  <span className="text-[11px] text-emerald-700/80 dark:text-emerald-300/80">
                    Auto-refreshing every 2.5s…
                  </span>
                </div>
              )}
              {!activeEmbedJob && lastEmbedJob && lastEmbedJob.state !== 'completed' && lastEmbedJob.last_error && (
                <div className="flex items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-800 dark:border-rose-900/70 dark:bg-rose-950/30 dark:text-rose-200">
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-rose-600 dark:text-rose-400" />
                  <div className="min-w-0">
                    <div className="font-semibold">
                      Last backfill job #{lastEmbedJob.job_id} ({lastEmbedJob.state}) failed:
                    </div>
                    <div className="mt-0.5 break-all font-mono text-[11px]">{lastEmbedJob.last_error}</div>
                  </div>
                </div>
              )}
              {!activeEmbedJob && lastEmbedJob && lastEmbedJob.state === 'completed' && lastEmbedJob.finalized_at && (
                <div className="flex items-center gap-1.5 text-[11px] text-slate-500">
                  <CheckCircle2 className="h-3.5 w-3.5 text-emerald-600" />
                  Last backfill job #{lastEmbedJob.job_id} ({lastEmbedJob.entity_type}) completed at{' '}
                  {new Date(lastEmbedJob.finalized_at).toLocaleString()}
                  {lastEmbedJob.attempt > 1 ? ` (attempt ${lastEmbedJob.attempt})` : ''}.
                </div>
              )}
              {embeddingsStatus.isLoading ? (
                <div className="text-xs text-slate-400">Loading embedding coverage…</div>
              ) : embeddingsStatus.data ? (
                <div className="grid gap-3 sm:grid-cols-2">
                  {embeddingsStatus.data.entities.map((e) => (
                    <div key={e.entity_type} className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
                      <div className="flex items-center justify-between text-xs">
                        <span className="font-mono font-medium text-slate-700 dark:text-slate-200">{e.entity_type}</span>
                        <span className="font-semibold tabular-nums text-emerald-700 dark:text-emerald-400">
                          {e.coverage_pct.toFixed(1)}%
                        </span>
                      </div>
                      <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800">
                        <div
                          className="h-full rounded-full bg-emerald-500 transition-all"
                          style={{ width: `${Math.min(100, Math.max(0, e.coverage_pct))}%` }}
                        />
                      </div>
                      <div className="mt-1.5 flex items-center justify-between text-[11px] text-slate-500 tabular-nums">
                        <span>{e.embedded.toLocaleString()} / {e.total.toLocaleString()} embedded</span>
                        {e.last_embedded_at && <span>Updated {new Date(e.last_embedded_at).toLocaleString()}</span>}
                      </div>
                    </div>
                  ))}
                </div>
              ) : (
                <div className="text-xs text-slate-400">Status unavailable.</div>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === 'application' && (
        <div className="space-y-5">
          <Card className="border-rose-200 dark:border-rose-900/70">
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base text-rose-700 dark:text-rose-400">
                <AlertTriangle className="h-4 w-4" /> Danger Zone
              </CardTitle>
            </CardHeader>
            <CardContent className="space-y-4">
              <p className="text-sm text-slate-600 dark:text-slate-300">
                <span className="font-semibold">Nuke Assets</span> menghapus <span className="font-semibold">seluruh</span> data operasional dan konfigurasi:
                catalog assets/columns, lineage, quality assertions, profiles, tags &amp; tag groups, classifications, glossary,
                approvals, services, ingestion runs + logs, audit logs, river jobs, domains, serta seluruh user dan role lain.
              </p>
              <div className="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
                Yang dipertahankan hanya bootstrap admin: user Anda saat ini, role <code>admin</code> beserta permission-nya,
                dan binding admin global — supaya UI tetap bisa dipakai. Tindakan ini <span className="font-semibold">tidak bisa dibatalkan</span>.
              </div>
              <div>
                <Button variant="destructive" onClick={() => { setNukeConfirm(''); setNukeOpen(true) }}>
                  <Trash2 className="h-4 w-4" /> Nuke Assets
                </Button>
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      <Modal title="Nuke Assets — konfirmasi" open={nukeOpen} onClose={() => { if (!nuke.isPending) { setNukeOpen(false); setNukeConfirm('') } }}>
        <div className="space-y-4 text-sm">
          <div className="flex items-start gap-2 rounded-md border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-800 dark:border-rose-800 dark:bg-rose-950/30 dark:text-rose-300">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
            <span>
              Semua asset, lineage, quality, glossary, approvals, services, ingestion runs, audit logs, domains, user/role lain
              akan dihapus permanen. Hanya admin Anda yang tersisa sebagai bootstrap.
            </span>
          </div>
          <div>
            <label htmlFor="nuke-confirm" className="mb-1 block text-[11px] font-semibold uppercase tracking-wider text-slate-500">
              Ketik <span className="font-mono text-rose-600">NUKE</span> untuk konfirmasi
            </label>
            <Input
              id="nuke-confirm"
              value={nukeConfirm}
              onChange={(e) => setNukeConfirm(e.target.value)}
              placeholder="NUKE"
              autoComplete="off"
              className="font-mono"
              onKeyDown={(e) => {
                if (e.key === 'Enter' && nukeConfirm.trim() === 'NUKE' && !nuke.isPending) nuke.mutate()
              }}
            />
          </div>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" disabled={nuke.isPending} onClick={() => { setNukeOpen(false); setNukeConfirm('') }}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={nuke.isPending || nukeConfirm.trim() !== 'NUKE'}
              onClick={() => nuke.mutate()}
            >
              <Trash2 className="h-4 w-4" /> {nuke.isPending ? 'Nuking…' : 'Nuke Assets'}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}