import { useMemo, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  CheckSquare,
  Copy,
  Lock,
  Plus,
  RotateCcw,
  Save,
  Search,
  Shield,
  Square,
  Star,
  Trash2,
} from 'lucide-react'
import { api, ApiError, type AdminPermission, type AdminRole } from '@/api/client'
import Modal from '@/components/modal'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { useToast } from '@/hooks/use-toast'
import { statusBadgeClass } from '@/lib/badges'
import { cn } from '@/lib/utils'
import { groupPermissions } from './permission-groups'

const LOCKED_ADMIN_PERMS = new Set(['admin:manage', 'roles:manage'])

interface RolesPermissionsTabProps {
  roles: AdminRole[]
  permissions: AdminPermission[]
  isLoading: boolean
  canManage?: boolean
}

export function RolesPermissionsTab({ roles, permissions, isLoading, canManage = true }: RolesPermissionsTabProps) {
  const queryClient = useQueryClient()
  const toast = useToast()

  const [selectedRoleId, setSelectedRoleId] = useState<string | null>(null)
  const [creating, setCreating] = useState(false)
  const [draftName, setDraftName] = useState('')
  const [draftDesc, setDraftDesc] = useState('')
  const [draftIsDefault, setDraftIsDefault] = useState(false)
  const [draftPerms, setDraftPerms] = useState<Set<string>>(() => new Set())
  const [dirty, setDirty] = useState(false)
  const [permSearch, setPermSearch] = useState('')
  const [onlySelected, setOnlySelected] = useState(false)
  const [deleteTarget, setDeleteTarget] = useState<AdminRole | null>(null)

  const defaultRole = useMemo(() => roles.find((r) => r.is_default) ?? null, [roles])

  const selectedRole = useMemo(() => {
    if (creating) return null
    return roles.find((r) => r.id === selectedRoleId) ?? roles[0] ?? null
  }, [creating, roles, selectedRoleId])

  // Sync draft state when selecting a role cleanly via explicit action handlers.
  const loadRoleIntoDraft = (role: AdminRole) => {
    setCreating(false)
    setSelectedRoleId(role.id)
    setDraftName(role.name)
    setDraftDesc(role.description)
    setDraftIsDefault(role.is_default)
    setDraftPerms(new Set(role.permissions))
    setDirty(false)
  }

  // Active values displayed in the editor (if user hasn't clicked a role yet, mirror selectedRole).
  const activeName = creating || dirty || selectedRoleId === selectedRole?.id ? draftName : (selectedRole?.name ?? '')
  const activeDesc = creating || dirty || selectedRoleId === selectedRole?.id ? draftDesc : (selectedRole?.description ?? '')
  const activePerms = useMemo(() => {
    if (creating || dirty || selectedRoleId === selectedRole?.id) return draftPerms
    return new Set(selectedRole?.permissions ?? [])
  }, [creating, dirty, selectedRoleId, selectedRole, draftPerms])

  const isEditingBuiltInAdmin = !creating && selectedRole?.name === 'admin'
  const isEditingSystem = !creating && Boolean(selectedRole?.is_system)

  const startCreate = (cloneFrom?: AdminRole) => {
    if (!canManage) return
    setCreating(true)
    setSelectedRoleId(null)
    setDraftName(cloneFrom ? `${cloneFrom.name}_custom` : '')
    setDraftDesc(cloneFrom ? `Cloned from ${cloneFrom.name}` : '')
    setDraftIsDefault(false)
    setDraftPerms(new Set(cloneFrom ? cloneFrom.permissions.filter((p) => !p.startsWith('metadata:')) : []))
    setDirty(true)
    setOnlySelected(false)
  }

  const ensureDraftSeeded = (): Set<string> => {
    if (!creating && selectedRoleId !== selectedRole?.id && selectedRole) {
      setSelectedRoleId(selectedRole.id)
      setDraftName(selectedRole.name)
      setDraftDesc(selectedRole.description)
      setDraftIsDefault(selectedRole.is_default)
      const next = new Set(selectedRole.permissions)
      setDraftPerms(next)
      return next
    }
    return new Set(activePerms)
  }

  const togglePerm = (code: string) => {
    if (!canManage) return
    if (isEditingBuiltInAdmin && LOCKED_ADMIN_PERMS.has(code)) return
    const next = ensureDraftSeeded()
    if (next.has(code)) next.delete(code)
    else next.add(code)
    setDraftPerms(next)
    setDirty(true)
  }

  const toggleGroup = (codes: string[], select: boolean) => {
    if (!canManage) return
    const next = ensureDraftSeeded()
    for (const c of codes) {
      if (isEditingBuiltInAdmin && LOCKED_ADMIN_PERMS.has(c)) {
        next.add(c)
        continue
      }
      if (select) next.add(c)
      else next.delete(c)
    }
    setDraftPerms(next)
    setDirty(true)
  }

  const grouped = useMemo(() => {
    const q = permSearch.trim().toLowerCase()
    const filtered = permissions.filter((p) => {
      if (onlySelected && !activePerms.has(p.code)) return false
      if (!q) return true
      return p.code.toLowerCase().includes(q) || p.description.toLowerCase().includes(q)
    })
    return groupPermissions(filtered)
  }, [permissions, permSearch, onlySelected, activePerms])

  const invalidateAll = () => {
    void queryClient.invalidateQueries({ queryKey: ['admin-roles'] })
    void queryClient.invalidateQueries({ queryKey: ['admin-overview'] })
    void queryClient.invalidateQueries({ queryKey: ['me'] })
  }

  const createMut = useMutation({
    mutationFn: () =>
      api.adminRoleCreate({
        name: activeName.trim().toLowerCase(),
        description: activeDesc.trim(),
        permissions: Array.from(activePerms).sort(),
        is_default: draftIsDefault,
      }),
    onSuccess: (created) => {
      toast.success(`Role “${created.name}” created (${created.permissions.length} permissions)`)
      invalidateAll()
      loadRoleIntoDraft(created)
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const updateMut = useMutation({
    mutationFn: () => {
      if (!selectedRole) throw new Error('No role selected')
      return api.adminRolePatch(selectedRole.id, {
        name: isEditingSystem ? undefined : activeName.trim().toLowerCase(),
        description: activeDesc.trim(),
        permissions: Array.from(activePerms).sort(),
      })
    },
    onSuccess: (updated) => {
      toast.success(`Role “${updated.name}” updated (${updated.permissions.length} permissions)`)
      invalidateAll()
      loadRoleIntoDraft(updated)
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const toggleDefaultMut = useMutation({
    mutationFn: (role: AdminRole) => api.adminRolePatch(role.id, { is_default: !role.is_default }),
    onSuccess: (updated) => {
      if (updated.is_default) {
        toast.success(`“${updated.name}” is now the default role for newly logged-in users.`)
      } else {
        toast.success(`“${updated.name}” is no longer the default role (new users will start with 0 permissions).`)
      }
      invalidateAll()
      if (selectedRole?.id === updated.id) {
        setDraftIsDefault(updated.is_default)
      }
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const deleteMut = useMutation({
    mutationFn: (id: string) => api.adminRoleDelete(id),
    onSuccess: () => {
      toast.success(`Role “${deleteTarget?.name ?? ''}” deleted`)
      setDeleteTarget(null)
      setSelectedRoleId(null)
      setDirty(false)
      invalidateAll()
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  if (isLoading) {
    return <Card><CardContent className="p-6 text-sm text-slate-500">Loading roles and permissions…</CardContent></Card>
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="space-y-1">
          <p className="text-xs text-slate-500">
            Granular <code className="font-mono">resource:action</code> permissions ({permissions.length} total across 7 modules). Bind roles to users globally or per domain in the <strong>Users</strong> tab.
          </p>
          <p className="flex flex-wrap items-center gap-1.5 text-xs text-slate-600 dark:text-slate-300">
            <Star className="h-3.5 w-3.5 text-amber-500" />
            <span>Default role for new SSO users:</span>
            {defaultRole ? (
              <Badge variant="palette" className="border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
                {defaultRole.name}
              </Badge>
            ) : (
              <span className="italic text-slate-500">None (strict default-deny — 0 permissions on first login)</span>
            )}
          </p>
        </div>
        {canManage && (
          <Button size="sm" onClick={() => startCreate()}>
            <Plus className="h-3.5 w-3.5" /> Create Role
          </Button>
        )}
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
        {/* Left: Role selector */}
        <div className="space-y-2 lg:col-span-4 xl:col-span-3">
          {roles.map((r) => {
            const isSelected = !creating && selectedRole?.id === r.id
            return (
              <div
                key={r.id}
                onClick={() => loadRoleIntoDraft(r)}
                role="button"
                tabIndex={0}
                onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') loadRoleIntoDraft(r) }}
                className={cn(
                  'cursor-pointer rounded-lg border p-3 transition-colors',
                  isSelected
                    ? 'border-emerald-500/80 bg-emerald-50/40 shadow-sm dark:border-emerald-500/60 dark:bg-emerald-950/20'
                    : 'border-slate-200 bg-white hover:border-slate-300 hover:bg-slate-50/70 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-slate-700',
                )}
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge variant="palette" className={statusBadgeClass('approved')}>{r.name}</Badge>
                    {r.is_system && (
                      <Badge variant="outline" className="!px-1.5 !py-0 !text-[9px]">system</Badge>
                    )}
                    {r.is_default && (
                      <Badge variant="palette" className="border-amber-200 bg-amber-50 !px-1.5 !py-0 !text-[9px] text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
                        <Star className="mr-0.5 inline h-2.5 w-2.5 fill-amber-500 text-amber-500" />
                        default
                      </Badge>
                    )}
                  </div>
                  {canManage && (
                    <div className="flex items-center gap-0.5" onClick={(e) => e.stopPropagation()}>
                      <button
                        type="button"
                        title={`Clone ${r.name}`}
                        aria-label={`Clone ${r.name}`}
                        onClick={() => startCreate(r)}
                        className="rounded p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800 dark:hover:text-slate-200"
                      >
                        <Copy className="h-3.5 w-3.5" />
                      </button>
                      {!r.is_system && (
                        <button
                          type="button"
                          title={r.binding_count > 0 ? 'Remove user bindings before deleting' : `Delete ${r.name}`}
                          aria-label={`Delete ${r.name}`}
                          disabled={r.binding_count > 0}
                          onClick={() => setDeleteTarget(r)}
                          className="rounded p-1 text-rose-500 hover:bg-rose-50 disabled:opacity-35 dark:hover:bg-rose-950/40"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      )}
                    </div>
                  )}
                </div>
                {r.description && (
                  <p className="mt-1 line-clamp-2 text-xs text-slate-500 dark:text-slate-400">{r.description}</p>
                )}
                <div className="mt-2 flex items-center justify-between text-[11px] text-slate-400">
                  <span className="tabular-nums font-medium text-slate-600 dark:text-slate-300">
                    {r.permissions.length} / {permissions.length} perms
                  </span>
                  <span className="tabular-nums">
                    {r.binding_count} binding{r.binding_count === 1 ? '' : 's'}
                  </span>
                </div>
              </div>
            )
          })}
        </div>

        {/* Right: Role Matrix Editor */}
        <div className="lg:col-span-8 xl:col-span-9">
          {(creating || selectedRole) ? (
            <Card>
              <CardHeader className="space-y-3 border-b border-slate-100 pb-4 dark:border-slate-800">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <CardTitle className="flex items-center gap-2 text-base">
                    <Shield className="h-4 w-4 text-emerald-600" />
                    {creating ? 'New Custom Role' : `Edit Role: ${selectedRole?.name}`}
                  </CardTitle>
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant="secondary" className="tabular-nums">
                      {activePerms.size} / {permissions.length} selected
                    </Badge>
                    {canManage && !creating && selectedRole && (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={isEditingBuiltInAdmin || toggleDefaultMut.isPending}
                        title={
                          isEditingBuiltInAdmin
                            ? 'Built-in admin role cannot be set as the default role for new users'
                            : selectedRole.is_default
                              ? 'Unset as default role for new users'
                              : 'Automatically assign this role to newly provisioned SSO users (replaces any current default)'
                        }
                        onClick={() => toggleDefaultMut.mutate(selectedRole)}
                        className={cn(
                          selectedRole.is_default && 'border-amber-300 bg-amber-50 text-amber-800 hover:bg-amber-100 dark:border-amber-700 dark:bg-amber-950/40 dark:text-amber-300',
                        )}
                      >
                        <Star className={cn('h-3.5 w-3.5', selectedRole.is_default && 'fill-amber-500 text-amber-500')} />
                        {selectedRole.is_default ? 'Default Role (Unset)' : 'Set as Default Role'}
                      </Button>
                    )}
                    {canManage && dirty && !creating && selectedRole && (
                      <Button size="sm" variant="ghost" onClick={() => loadRoleIntoDraft(selectedRole)}>
                        <RotateCcw className="h-3.5 w-3.5" /> Reset
                      </Button>
                    )}
                    {canManage && creating && (
                      <Button size="sm" variant="ghost" onClick={() => { setCreating(false); setDirty(false) }}>
                        Cancel
                      </Button>
                    )}
                    {canManage && (
                      <Button
                        size="sm"
                        disabled={
                          (creating ? createMut.isPending : updateMut.isPending) ||
                          !activeName.trim() ||
                          (!creating && !dirty)
                        }
                        onClick={() => (creating ? createMut.mutate() : updateMut.mutate())}
                      >
                        <Save className="h-3.5 w-3.5" />
                        {creating
                          ? (createMut.isPending ? 'Creating…' : 'Create Role')
                          : (updateMut.isPending ? 'Saving…' : 'Save Role')}
                      </Button>
                    )}
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="space-y-1 text-xs">
                    <span className="font-medium text-slate-600 dark:text-slate-300">
                      Role slug {isEditingSystem && '(system role — locked)'}
                    </span>
                    <Input
                      value={activeName}
                      disabled={!canManage || isEditingSystem}
                      onChange={(e) => {
                        ensureDraftSeeded()
                        setDraftName(e.target.value)
                        setDirty(true)
                      }}
                      placeholder="e.g. new_user, business_analyst, dq_auditor"
                      className="h-8 font-mono text-xs"
                    />
                  </label>
                  <label className="space-y-1 text-xs">
                    <span className="font-medium text-slate-600 dark:text-slate-300">Description</span>
                    <Input
                      value={activeDesc}
                      disabled={!canManage}
                      onChange={(e) => {
                        ensureDraftSeeded()
                        setDraftDesc(e.target.value)
                        setDirty(true)
                      }}
                      placeholder="Short summary of this role's purpose"
                      className="h-8 text-xs"
                    />
                  </label>
                </div>

                {creating && canManage && (
                  <label className="flex cursor-pointer items-center gap-2 rounded-md border border-amber-200/80 bg-amber-50/50 px-3 py-2 text-xs text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/20 dark:text-amber-200">
                    <input
                      type="checkbox"
                      checked={draftIsDefault}
                      onChange={(e) => setDraftIsDefault(e.target.checked)}
                    />
                    <Star className="h-3.5 w-3.5 shrink-0 text-amber-500" />
                    <span>
                      Set as default role for newly logged-in SSO users (only 1 default role is allowed; replaces any existing default)
                    </span>
                  </label>
                )}

                {/* Permission filter bar */}
                <div className="flex flex-wrap items-center gap-2 pt-1">
                  <div className="relative min-w-[200px] flex-1">
                    <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
                    <input
                      type="text"
                      value={permSearch}
                      onChange={(e) => setPermSearch(e.target.value)}
                      placeholder="Filter permissions (e.g. sample_data, docs, security, ingestion…)"
                      aria-label="Filter permissions"
                      className="h-8 w-full rounded-md border border-slate-200 bg-white pl-8 pr-2.5 text-xs focus:border-emerald-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950"
                    />
                  </div>
                  <button
                    type="button"
                    onClick={() => setOnlySelected((v) => !v)}
                    className={cn(
                      'h-8 rounded-md border px-2.5 text-xs font-medium transition-colors',
                      onlySelected
                        ? 'border-emerald-600 bg-emerald-50 text-emerald-800 dark:border-emerald-500 dark:bg-emerald-950/40 dark:text-emerald-300'
                        : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300',
                    )}
                  >
                    Selected Only
                  </button>
                  {canManage && (
                    <>
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-8 text-xs"
                        onClick={() => toggleGroup(permissions.filter((p) => !p.code.startsWith('metadata:')).map((p) => p.code), true)}
                      >
                        Select All Granular
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-8 text-xs"
                        onClick={() => toggleGroup(permissions.map((p) => p.code), false)}
                      >
                        Clear All
                      </Button>
                    </>
                  )}
                </div>
              </CardHeader>

              <CardContent className="space-y-4 p-5">
                {grouped.length === 0 ? (
                  <p className="py-8 text-center text-xs text-slate-500">No permissions match your filter.</p>
                ) : (
                  grouped.map((grp) => {
                    const grpCodes = grp.permissions.map((p) => p.code)
                    const checkedCount = grpCodes.filter((c) => activePerms.has(c)).length
                    return (
                      <div
                        key={grp.id}
                        className={cn(
                          'overflow-hidden rounded-lg border',
                          grp.id === 'legacy'
                            ? 'border-amber-200/80 bg-amber-50/20 dark:border-amber-900/50 dark:bg-amber-950/10'
                            : 'border-slate-200 dark:border-slate-800',
                        )}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-100 bg-slate-50/80 px-3.5 py-2 dark:border-slate-800 dark:bg-slate-900/70">
                          <div>
                            <div className="flex items-center gap-2">
                              <span className="text-xs font-semibold text-slate-900 dark:text-slate-100">{grp.label}</span>
                              <span className="rounded bg-slate-200/70 px-1.5 py-0.5 text-[10px] font-medium tabular-nums text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                                {checkedCount}/{grp.permissions.length}
                              </span>
                            </div>
                            <p className="text-[11px] text-slate-500">{grp.description}</p>
                          </div>
                          {canManage && (
                            <div className="flex items-center gap-1.5 text-[11px]">
                              <button
                                type="button"
                                onClick={() => toggleGroup(grpCodes, true)}
                                className="rounded px-2 py-0.5 font-medium text-emerald-700 hover:bg-emerald-50 dark:text-emerald-400 dark:hover:bg-emerald-950/40"
                              >
                                Select all
                              </button>
                              <button
                                type="button"
                                onClick={() => toggleGroup(grpCodes, false)}
                                className="rounded px-2 py-0.5 font-medium text-slate-500 hover:bg-slate-100 dark:text-slate-400 dark:hover:bg-slate-800"
                              >
                                Clear
                              </button>
                            </div>
                          )}
                        </div>

                        <div className="grid grid-cols-1 divide-y divide-slate-100 md:grid-cols-2 md:divide-y-0 dark:divide-slate-800/60">
                          {grp.permissions.map((p) => {
                            const checked = activePerms.has(p.code)
                            const locked = !canManage || (isEditingBuiltInAdmin && LOCKED_ADMIN_PERMS.has(p.code))
                            return (
                              <button
                                key={p.id}
                                type="button"
                                disabled={locked}
                                onClick={() => togglePerm(p.code)}
                                className={cn(
                                  'flex items-start gap-2.5 border-b border-slate-100 px-3.5 py-2.5 text-left transition-colors last:border-b-0 hover:bg-slate-50/80 disabled:cursor-not-allowed disabled:opacity-75 dark:border-slate-800/60 dark:hover:bg-slate-800/40',
                                  checked && 'bg-emerald-50/25 dark:bg-emerald-950/15',
                                )}
                              >
                                {isEditingBuiltInAdmin && LOCKED_ADMIN_PERMS.has(p.code) ? (
                                  <Lock className="mt-0.5 h-4 w-4 shrink-0 text-amber-600" />
                                ) : checked ? (
                                  <CheckSquare className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" />
                                ) : (
                                  <Square className="mt-0.5 h-4 w-4 shrink-0 text-slate-300 dark:text-slate-600" />
                                )}
                                <div className="min-w-0 flex-1">
                                  <div className="font-mono text-xs font-medium text-slate-900 dark:text-slate-100">
                                    {p.code}
                                  </div>
                                  <div className="mt-0.5 text-[11px] leading-snug text-slate-500 dark:text-slate-400">
                                    {p.description}
                                  </div>
                                </div>
                              </button>
                            )
                          })}
                        </div>
                      </div>
                    )
                  })
                )}
              </CardContent>
            </Card>
          ) : null}
        </div>
      </div>

      <Modal
        title={`Delete Role — ${deleteTarget?.name ?? ''}`}
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
      >
        <div className="space-y-3 text-sm">
          <p>
            Are you sure you want to delete custom role <span className="font-mono font-medium">{deleteTarget?.name}</span>?
          </p>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={deleteMut.isPending || !deleteTarget}
              onClick={() => deleteTarget && deleteMut.mutate(deleteTarget.id)}
            >
              {deleteMut.isPending ? 'Deleting…' : 'Delete Role'}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
