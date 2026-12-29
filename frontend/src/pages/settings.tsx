import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, AlertTriangle, CheckCircle2, Play, Server, Trash2, UploadCloud, Users } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { useAuth, usePermission } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import Modal from '@/components/modal'
import { domainBadgeClass, statusBadgeClass } from '@/lib/badges'
import { formatDateTime } from '@/lib/utils'
import { useToast } from '@/components/toast'
import { ForbiddenPage } from '@/pages/errors'

type SettingsTab = 'overview' | 'rbac' | 'audit' | 'diagnostics' | 'application'

const AUDIT_BADGE: Record<string, string> = {
  auth: 'bg-sky-50 text-sky-700 border-sky-200 dark:bg-sky-950/40 dark:text-sky-300 dark:border-sky-800',
  ingestion: 'bg-violet-50 text-violet-700 border-violet-200 dark:bg-violet-950/40 dark:text-violet-300 dark:border-violet-800',
  governance: 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800',
  admin: 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-950/40 dark:text-emerald-300 dark:border-emerald-800',
}

function auditCategory(action: string): keyof typeof AUDIT_BADGE {
  if (action.startsWith('auth.')) return 'auth'
  if (action.startsWith('ingestion.') || action.startsWith('job.')) return 'ingestion'
  if (
    action.startsWith('glossary.') ||
    action.startsWith('governance.') ||
    action.startsWith('approval.') ||
    action.startsWith('classification.') ||
    action.startsWith('asset.') ||
    action.startsWith('quality.') ||
    action.startsWith('user.')
  ) return 'governance'
  return 'admin'
}

export default function SettingsPage() {
  const canAdmin = usePermission('admin:manage')
  const canIngest = usePermission('ingestion:run')
  const { me } = useAuth()
  const toast = useToast()
  const queryClient = useQueryClient()
  const [tab, setTab] = useState<SettingsTab>('overview')
  const [nukeOpen, setNukeOpen] = useState(false)
  const [nukeConfirm, setNukeConfirm] = useState('')
  const [lastJobId, setLastJobId] = useState<number | null>(null)
  const [pingError, setPingError] = useState<string | null>(null)

  const overview = useQuery({ queryKey: ['admin-overview'], queryFn: api.adminOverview, enabled: canAdmin })
  const roles = useQuery({ queryKey: ['admin-roles'], queryFn: api.adminRoles, enabled: canAdmin })
  const perms = useQuery({ queryKey: ['admin-permissions'], queryFn: api.adminPermissions, enabled: canAdmin })
  const health = useQuery({
    queryKey: ['healthz'],
    queryFn: async () => {
      const res = await fetch('/healthz')
      return res.json() as Promise<{ status: string }>
    },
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

  if (!canAdmin) return <ForbiddenPage />

  const tabs: [SettingsTab, string][] = [
    ['overview', 'Overview'],
    ['rbac', 'Roles & Permissions'],
    ['audit', 'Audit Logs'],
    ['diagnostics', 'Diagnostics'],
    ['application', 'Application'],
  ]

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Settings</h1>
          <p className="text-sm text-slate-500">General settings, user management, roles, audit logs, and diagnostics (requires admin:manage).</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Link to="/settings/users">
            <Button variant="outline"><Users className="h-4 w-4" /> Manage Users</Button>
          </Link>
          <Link to="/domains">
            <Button variant="outline">Manage Domains</Button>
          </Link>
          {canIngest && (
            <Link to="/settings/ingestion">
              <Button><UploadCloud className="h-4 w-4" /> dbt Ingestion</Button>
            </Link>
          )}
        </div>
      </div>

      <div className="flex gap-1 overflow-x-auto border-b border-slate-200 dark:border-slate-800">
        {tabs.map(([key, label]) => (
          <button
            key={key}
            type="button"
            onClick={() => setTab(key)}
            className={`whitespace-nowrap border-b-2 px-3 py-2 text-sm font-medium transition-colors ${
              tab === key ? 'border-emerald-600 text-emerald-700 dark:text-emerald-400' : 'border-transparent text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
            }`}
          >
            {label}
          </button>
        ))}
      </div>

      {tab === 'overview' && (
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

      {tab === 'rbac' && (
        <div className="grid gap-4 lg:grid-cols-2">
          <Card>
            <CardHeader><CardTitle className="text-base">Roles → permissions</CardTitle></CardHeader>
            <CardContent className="p-0">
              <div className="divide-y divide-slate-100 dark:divide-slate-800">
                {(roles.data?.roles ?? []).map((r) => (
                  <div key={r.id} className="px-6 py-3">
                    <div className="flex items-center gap-2">
                      <Badge variant="palette" className={statusBadgeClass('approved')}>{r.name}</Badge>
                      <span className="text-xs text-slate-500">{r.description}</span>
                    </div>
                    <div className="mt-1.5 flex flex-wrap gap-1">
                      {r.permissions.map((p) => (
                        <code key={p} className="rounded bg-slate-100 px-1.5 py-0.5 text-[10px] dark:bg-slate-800">{p}</code>
                      ))}
                    </div>
                  </div>
                ))}
              </div>
            </CardContent>
          </Card>
          <Card>
            <CardHeader><CardTitle className="text-base">Permissions</CardTitle></CardHeader>
            <CardContent className="p-0">
              <div className="divide-y divide-slate-100 dark:divide-slate-800">
                {(perms.data?.permissions ?? []).map((p) => (
                  <div key={p.id} className="flex items-center justify-between px-6 py-2.5 text-sm">
                    <code className="font-mono">{p.code}</code>
                    <span className="text-xs text-slate-500">{p.description}</span>
                  </div>
                ))}
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {tab === 'audit' && (
        <Card>
          <CardHeader><CardTitle className="text-base">Recent audit logs</CardTitle></CardHeader>
          <CardContent className="p-0">
            <div className="divide-y divide-slate-100 px-6 dark:divide-slate-800">
              {overview.isLoading && <p className="py-6 text-sm text-slate-500">Loading audit logs…</p>}
              {!overview.isLoading && (overview.data?.recent_audit_logs.length ?? 0) === 0 && (
                <p className="py-6 text-sm text-slate-500">No audit logs yet.</p>
              )}
              {(overview.data?.recent_audit_logs ?? []).map((l) => {
                const cat = auditCategory(l.action)
                return (
                  <div key={l.id} className="flex flex-wrap items-center justify-between gap-2 py-2.5">
                    <div className="flex min-w-0 items-center gap-2">
                      <Badge variant="palette" className={`${AUDIT_BADGE[cat]} shrink-0`}>{cat}</Badge>
                      <span className="truncate font-mono text-xs">{l.action}</span>
                    </div>
                    <div className="flex items-center gap-2 text-[11px] text-slate-500">
                      <span className="truncate">{l.resource_type}{l.resource_id ? ` · ${l.resource_id}` : ''}</span>
                      <span>{formatDateTime(l.created_at)}</span>
                    </div>
                  </div>
                )
              })}
            </div>
          </CardContent>
        </Card>
      )}

      {tab === 'diagnostics' && (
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
                <Button disabled={!canIngest || ping.isPending} onClick={() => ping.mutate()}>
                  <Play className="h-4 w-4" />
                  {ping.isPending ? 'Enqueuing…' : 'Test Ping Job'}
                </Button>
                {!canIngest && <span className="text-xs text-slate-500">Your role does not include <code>ingestion:run</code>.</span>}
                {lastJobId !== null && <span className="text-xs text-emerald-700 dark:text-emerald-400">Last enqueued job_id: <code className="font-mono font-semibold">{lastJobId}</code></span>}
                {pingError && <span className="text-xs text-rose-600">{pingError}</span>}
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {tab === 'application' && (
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