import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Search, Trash2, UserX, X } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { AdminUser, UserBindingInput } from '@/api/client'
import { useAuth, useHasAnyPermission } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { domainBadgeClass, statusBadgeClass } from '@/lib/badges'
import { useToast } from '@/hooks/use-toast'
import Modal from '@/components/modal'

const FALLBACK_ROLES = ['viewer', 'custodian', 'data_engineer', 'data_steward', 'data_owner', 'admin']
const PAGE_SIZE = 10

type BindingRow = { role_name: string; domain_id: string }

function bindingsToRows(bindings: AdminUser['bindings']): BindingRow[] {
  return bindings.map((b) => ({ role_name: b.role, domain_id: b.domain_id ?? '' }))
}

function rowsToBindings(rows: BindingRow[]): UserBindingInput[] {
  return rows
    .filter((r) => r.role_name)
    .map((r) => ({ role_name: r.role_name, domain_id: r.domain_id || null }))
}

export default function SettingsUsersPage({ embedded = false }: { embedded?: boolean }) {
  const { me } = useAuth()
  const canManageUsers = useHasAnyPermission(['users:manage', 'admin:manage'])
  const canManageDomains = useHasAnyPermission(['domains:manage', 'admin:manage'])
  const toast = useToast()
  const qc = useQueryClient()

  const [qInput, setQInput] = useState('')
  const [q, setQ] = useState('')
  const [roleFilter, setRoleFilter] = useState('')
  const [statusFilter, setStatusFilter] = useState('')
  const [offset, setOffset] = useState(0)

  const [modalOpen, setModalOpen] = useState<'create' | 'edit' | null>(null)
  const [editUser, setEditUser] = useState<AdminUser | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const [form, setForm] = useState<{ email: string; display_name: string; is_active: boolean; bindings: BindingRow[] }>({
    email: '', display_name: '', is_active: true, bindings: [{ role_name: 'viewer', domain_id: '' }],
  })

  const [deleteTarget, setDeleteTarget] = useState<AdminUser | null>(null)
  const [deleteError, setDeleteError] = useState<string | null>(null)

  const users = useQuery({
    queryKey: ['admin-users-page', q, roleFilter, statusFilter, offset],
    queryFn: () => api.adminUsers({ q: q || undefined, role: roleFilter || undefined, status: statusFilter || undefined, limit: PAGE_SIZE, offset }),
  })
  const rolesQuery = useQuery({ queryKey: ['admin-roles'], queryFn: api.adminRoles })
  const domains = useQuery({
    queryKey: ['admin-domains-lookup'],
    queryFn: api.adminDomains,
    enabled: canManageDomains,
  })

  const liveRoles = rolesQuery.data?.roles ?? []
  const roleOptions = liveRoles.length > 0
    ? liveRoles.map((r) => ({ value: r.name, label: r.is_default ? `${r.name} (default)` : r.name }))
    : FALLBACK_ROLES.map((r) => ({ value: r, label: r }))
  const defaultNewBindingRole = liveRoles.find((r) => r.is_default)?.name ?? liveRoles[0]?.name ?? 'viewer'

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: ['admin-users-page'] })
    await qc.invalidateQueries({ queryKey: ['admin-roles'] })
    await qc.invalidateQueries({ queryKey: ['admin-overview'] })
  }

  const createUser = useMutation({
    mutationFn: () =>
      api.adminUserCreate({
        email: form.email.trim(),
        display_name: form.display_name.trim(),
        is_active: form.is_active,
        bindings: rowsToBindings(form.bindings),
      }),
    onSuccess: async (u) => {
      setModalOpen(null)
      setFormError(null)
      toast.success(`User ${u.email} created.`)
      await refresh()
    },
    onError: (err) => setFormError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const patchUser = useMutation({
    mutationFn: () =>
      api.adminUserPatch(editUser!.id, {
        email: form.email.trim(),
        display_name: form.display_name.trim(),
        is_active: form.is_active,
        bindings: rowsToBindings(form.bindings),
      }),
    onSuccess: async (u) => {
      setModalOpen(null)
      setEditUser(null)
      setFormError(null)
      toast.success(`User ${u.email} updated.`)
      await refresh()
      if (editUser?.id === me?.user.id) void api.me()
    },
    onError: (err) => setFormError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const deleteUser = useMutation({
    mutationFn: (id: string) => api.adminUserDelete(id),
    onSuccess: async () => {
      setDeleteTarget(null)
      setDeleteError(null)
      toast.success('User deleted (deactivated and bindings revoked).')
      await refresh()
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? `${err.status} ${err.message}` : String(err)
      setDeleteError(msg)
      toast.error(msg)
    },
  })

  const openCreate = () => {
    setEditUser(null)
    setForm({ email: '', display_name: '', is_active: true, bindings: [{ role_name: defaultNewBindingRole, domain_id: '' }] })
    setFormError(null)
    setModalOpen('create')
  }
  const openEdit = (u: AdminUser) => {
    setEditUser(u)
    setForm({ email: u.email, display_name: u.display_name, is_active: u.is_active, bindings: bindingsToRows(u.bindings) })
    setFormError(null)
    setModalOpen('edit')
  }
  const openDelete = (u: AdminUser) => {
    setDeleteError(null)
    setDeleteTarget(u)
  }

  const submitSearch = () => {
    setQ(qInput.trim())
    setOffset(0)
  }
  const applyFilter = (setter: (v: string) => void, v: string) => {
    setter(v)
    setOffset(0)
  }

  const domainOptions = domains.data?.domains ?? []
  const rowsUsers = users.data?.users ?? []
  const total = users.data?.total ?? 0
  const hasPrev = offset > 0
  const hasNext = offset + PAGE_SIZE < total

  const setBinding = (idx: number, patch: Partial<BindingRow>) => {
    setForm((f) => ({ ...f, bindings: f.bindings.map((b, i) => (i === idx ? { ...b, ...patch } : b)) }))
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        {embedded ? (
          <p className="text-xs text-slate-500">
            Create, edit, and deactivate users and assign global or domain-scoped role bindings.
          </p>
        ) : (
          <div>
            <h1 className="text-2xl font-bold tracking-tight">Users</h1>
            <p className="text-sm text-slate-500">Create, edit, and deactivate users with role bindings.</p>
          </div>
        )}
        {canManageUsers && (
          <Button size={embedded ? 'sm' : 'default'} onClick={openCreate}>
            <Plus className="h-4 w-4" /> New User
          </Button>
        )}
      </div>

      <Card>
        <CardContent className="p-4">
          <div className="flex flex-wrap items-center gap-2 sm:gap-3">
            <div className="relative min-w-0 flex-[1_1_220px]">
              <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
              <Input
                value={qInput}
                onChange={(e) => setQInput(e.target.value)}
                onKeyDown={(e) => { if (e.key === 'Enter') submitSearch() }}
                placeholder="Search name or email…"
                className="h-10 w-full pl-9 text-sm"
              />
            </div>
            <div className="min-w-[140px] flex-[1_1_160px] sm:max-w-[200px]">
              <SelectMenu
                value={roleFilter}
                onValueChange={(v) => applyFilter(setRoleFilter, v)}
                ariaLabel="Filter role"
                size="md"
                className="w-full min-w-0"
                options={[{ value: '', label: 'All roles' }, ...roleOptions]}
              />
            </div>
            <div className="min-w-[130px] flex-[1_1_150px] sm:max-w-[180px]">
              <SelectMenu
                value={statusFilter}
                onValueChange={(v) => applyFilter(setStatusFilter, v)}
                ariaLabel="Filter status"
                size="md"
                className="w-full min-w-0"
                options={[{ value: '', label: 'Any status' }, { value: 'active', label: 'Active' }, { value: 'inactive', label: 'Inactive' }]}
              />
            </div>
            <Button variant="outline" className="h-10 shrink-0" onClick={submitSearch}>Search</Button>
            <span className="ml-auto shrink-0 text-xs text-slate-500">{users.isLoading ? 'Loading…' : `${total} user${total === 1 ? '' : 's'}`}</span>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">User</th>
                  <th className="px-4 py-2.5 font-medium">Email</th>
                  <th className="px-4 py-2.5 font-medium">Role bindings</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  {canManageUsers && <th className="px-4 py-2.5 text-right font-medium">Actions</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {users.isLoading && [0, 1, 2].map((i) => (
                  <tr key={i} className="animate-pulse">
                    <td colSpan={canManageUsers ? 5 : 4} className="px-4 py-3"><div className="h-4 w-full rounded bg-slate-100 dark:bg-slate-800" /></td>
                  </tr>
                ))}
                {!users.isLoading && rowsUsers.length === 0 && (
                  <tr><td colSpan={canManageUsers ? 5 : 4} className="px-4 py-12 text-center text-slate-500">No users match the current filters.</td></tr>
                )}
                {rowsUsers.map((u) => (
                  <tr key={u.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                    <td className="px-4 py-2.5">
                      <div className="font-medium">{u.display_name}</div>
                      {u.id === me?.user.id && <span className="text-[10px] text-slate-400">(you)</span>}
                    </td>
                    <td className="px-4 py-2.5 text-xs text-slate-600 dark:text-slate-300">{u.email}</td>
                    <td className="px-4 py-2.5">
                      <div className="flex flex-wrap gap-1">
                        {u.bindings.length === 0 && <Badge variant="outline">no binding</Badge>}
                        {u.bindings.map((b, i) => (
                          <span key={`${b.role}-${b.domain_slug ?? 'g'}-${i}`} className={`inline-flex items-center rounded-full border px-2 py-0.5 text-xs ${domainBadgeClass(b.domain_slug)}`}>
                            {b.role}{b.domain_slug ? ` @ ${b.domain_name || b.domain_slug}` : ' · global'}
                          </span>
                        ))}
                      </div>
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={statusBadgeClass(u.is_active ? 'active' : 'inactive')}>{u.is_active ? 'active' : 'inactive'}</Badge>
                    </td>
                    {canManageUsers && (
                      <td className="px-4 py-2.5">
                        <div className="flex justify-end gap-1">
                          <Button size="icon" variant="ghost" title="Edit user" onClick={() => openEdit(u)}>
                            <Pencil className="h-3.5 w-3.5" />
                          </Button>
                          <Button size="icon" variant="ghost" title="Delete user" onClick={() => openDelete(u)}>
                            <Trash2 className="h-3.5 w-3.5 text-rose-500" />
                          </Button>
                        </div>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {total > PAGE_SIZE && (
            <div className="flex items-center justify-between border-t border-slate-100 px-4 py-2.5 text-xs text-slate-500 dark:border-slate-800">
              <span>Showing {offset + 1}–{Math.min(offset + PAGE_SIZE, total)} of {total}</span>
              <div className="flex gap-2">
                <Button size="sm" variant="outline" disabled={!hasPrev} onClick={() => setOffset(Math.max(0, offset - PAGE_SIZE))}>Previous</Button>
                <Button size="sm" variant="outline" disabled={!hasNext} onClick={() => setOffset(offset + PAGE_SIZE)}>Next</Button>
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Create / edit modal */}
      <Modal title={modalOpen === 'edit' ? `Edit User — ${editUser?.display_name ?? ''}` : 'New User'} open={modalOpen !== null} onClose={() => setModalOpen(null)}>
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Display name *</label>
            <Input value={form.display_name} onChange={(e) => setForm({ ...form, display_name: e.target.value })} placeholder="e.g. Jane Doe" />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Email *</label>
            <Input value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} placeholder="e.g. jane@lensadata.local" />
          </div>
          <label className="flex cursor-pointer items-center gap-2 text-sm">
            <input type="checkbox" checked={form.is_active} onChange={(e) => setForm({ ...form, is_active: e.target.checked })} />
            Active (can sign in)
          </label>
          <div>
            <div className="mb-1 flex items-center justify-between">
              <span className="text-xs font-medium text-slate-500">Role bindings</span>
              <Button size="sm" variant="outline" type="button" onClick={() => setForm((f) => ({ ...f, bindings: [...f.bindings, { role_name: defaultNewBindingRole, domain_id: '' }] }))}>
                <Plus className="h-3 w-3" /> Add binding
              </Button>
            </div>
            <div className="space-y-1.5">
              {form.bindings.length === 0 && <p className="text-xs text-slate-500">No bindings — user will have default-deny access.</p>}
              {form.bindings.map((b, idx) => (
                <div key={idx} className="flex items-center gap-1.5">
                  <SelectMenu
                    value={b.role_name}
                    onValueChange={(v) => setBinding(idx, { role_name: v })}
                    ariaLabel="Role"
                    options={roleOptions}
                  />
                  <SelectMenu
                    value={b.domain_id}
                    onValueChange={(v) => setBinding(idx, { domain_id: v })}
                    ariaLabel="Domain scope"
                    options={[{ value: '', label: 'Global' }, ...domainOptions.map((d) => ({ value: d.id, label: d.name || d.slug }))]}
                  />
                  <Button size="icon" variant="ghost" type="button" aria-label="Remove binding" onClick={() => setForm((f) => ({ ...f, bindings: f.bindings.filter((_, i) => i !== idx) }))}>
                    <X className="h-3.5 w-3.5 text-slate-400" />
                  </Button>
                </div>
              ))}
            </div>
            <p className="mt-1 text-[11px] text-slate-400">Saving replaces the user&apos;s existing bindings with this list.</p>
          </div>
          {formError && <p className="text-sm text-rose-600">{formError}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setModalOpen(null)}>Cancel</Button>
            <Button
              disabled={!form.email.trim() || !form.display_name.trim() || createUser.isPending || patchUser.isPending}
              onClick={() => (modalOpen === 'edit' ? patchUser.mutate() : createUser.mutate())}
            >
              {modalOpen === 'edit' ? 'Save Changes' : 'Create User'}
            </Button>
          </div>
        </div>
      </Modal>

      {/* Delete confirmation */}
      <Modal title="Delete User" open={deleteTarget !== null} onClose={() => setDeleteTarget(null)}>
        <div className="space-y-3">
          <div className="flex items-start gap-2 rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
            <UserX className="mt-0.5 h-4 w-4 shrink-0" />
            <div>
              <p className="font-medium">This soft-deletes the user: {deleteTarget?.display_name} ({deleteTarget?.email})</p>
              <ul className="mt-1 list-disc space-y-0.5 pl-4">
                <li>The user is deactivated (cannot sign in) and all role bindings are revoked.</li>
                <li>Historical references remain readable: if the user is a domain default owner/steward, asset owner/steward, or approval actor, those references stay attached to the inactive account.</li>
                <li>The email remains reserved and cannot be reused for a new user.</li>
                <li>You cannot delete yourself, and the last global admin cannot be deleted.</li>
              </ul>
            </div>
          </div>
          {deleteError && <p className="text-sm text-rose-600">{deleteError}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setDeleteTarget(null)}>Cancel</Button>
            <Button variant="destructive" disabled={deleteUser.isPending} onClick={() => deleteTarget && deleteUser.mutate(deleteTarget.id)}>
              {deleteUser.isPending ? 'Deleting…' : 'Delete User'}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}