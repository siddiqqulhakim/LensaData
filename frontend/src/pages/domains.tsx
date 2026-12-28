import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Power, Trash2 } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { AdminDomain } from '@/api/client'
import { usePermission } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { domainBadgeClass, statusBadgeClass } from '@/lib/badges'
import { useToast } from '@/components/toast'
import Modal from '@/components/modal'
import { ForbiddenPage } from '@/pages/errors'

export default function DomainsPage() {
  const canAdmin = usePermission('admin:manage')
  const toast = useToast()
  const qc = useQueryClient()

  const [domainModal, setDomainModal] = useState<'create' | 'edit' | null>(null)
  const [editDomain, setEditDomain] = useState<AdminDomain | null>(null)
  const [domainForm, setDomainForm] = useState({ slug: '', name: '', description: '', default_owner_user_id: '', default_steward_user_id: '' })
  const [domainError, setDomainError] = useState<string | null>(null)

  const domains = useQuery({ queryKey: ['admin-domains'], queryFn: api.adminDomains, enabled: canAdmin })
  const users = useQuery({ queryKey: ['admin-users-lookup'], queryFn: () => api.adminUsers({ limit: 100 }), enabled: canAdmin })

  const createDomain = useMutation({
    mutationFn: () =>
      api.adminDomainCreate({
        slug: domainForm.slug.trim(),
        name: domainForm.name.trim(),
        description: domainForm.description.trim(),
        default_owner_user_id: domainForm.default_owner_user_id || null,
        default_steward_user_id: domainForm.default_steward_user_id || null,
      }),
    onSuccess: async () => {
      setDomainModal(null)
      setDomainError(null)
      toast.success('Domain created.')
      await qc.invalidateQueries({ queryKey: ['admin-domains'] })
    },
    onError: (err) => setDomainError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const patchDomain = useMutation({
    mutationFn: () => {
      const body: Record<string, unknown> = {
        name: domainForm.name.trim(),
        description: domainForm.description.trim(),
        default_owner_user_id: domainForm.default_owner_user_id || null,
        default_steward_user_id: domainForm.default_steward_user_id || null,
      }
      if (editDomain) body.clear_owner = !domainForm.default_owner_user_id
      if (editDomain) body.clear_steward = !domainForm.default_steward_user_id
      return api.adminDomainPatch(editDomain!.id, body as never)
    },
    onSuccess: async () => {
      setDomainModal(null)
      setEditDomain(null)
      setDomainError(null)
      toast.success('Domain updated.')
      await qc.invalidateQueries({ queryKey: ['admin-domains'] })
      await qc.invalidateQueries({ queryKey: ['catalog-assets'] })
    },
    onError: (err) => setDomainError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const toggleActive = useMutation({
    mutationFn: (d: AdminDomain) => api.adminDomainPatch(d.id, { is_active: !d.is_active }),
    onSuccess: async () => {
      toast.success('Domain status updated.')
      await qc.invalidateQueries({ queryKey: ['admin-domains'] })
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const deleteDomain = useMutation({
    mutationFn: (id: string) => api.adminDomainDelete(id),
    onSuccess: async () => {
      toast.success('Domain deleted.')
      await qc.invalidateQueries({ queryKey: ['admin-domains'] })
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const domainOptions = useMemo(() => domains.data?.domains ?? [], [domains.data])

  const openCreateDomain = () => {
    setDomainForm({ slug: '', name: '', description: '', default_owner_user_id: '', default_steward_user_id: '' })
    setDomainError(null)
    setDomainModal('create')
  }
  const openEditDomain = (d: AdminDomain) => {
    setEditDomain(d)
    setDomainForm({
      slug: d.slug,
      name: d.name,
      description: d.description ?? '',
      default_owner_user_id: d.default_owner_user_id ?? '',
      default_steward_user_id: d.default_steward_user_id ?? '',
    })
    setDomainError(null)
    setDomainModal('edit')
  }

  if (!canAdmin) return <ForbiddenPage />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Domains</h1>
          <p className="text-sm text-slate-500">Manage data domains, default owners/stewards, and active status.</p>
        </div>
        <Button onClick={openCreateDomain}><Plus className="h-4 w-4" /> New Domain</Button>
      </div>
      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Slug</th>
                  <th className="px-4 py-2.5 font-medium">Name</th>
                  <th className="px-4 py-2.5 font-medium">Default Owner</th>
                  <th className="px-4 py-2.5 font-medium">Default Steward</th>
                  <th className="px-4 py-2.5 text-right font-medium">Assets</th>
                  <th className="px-4 py-2.5 text-right font-medium">Bindings</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {domains.isLoading && (
                  <tr><td colSpan={8} className="px-4 py-8 text-center text-slate-500">Loading domains…</td></tr>
                )}
                {domainOptions.map((d) => (
                  <tr key={d.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                    <td className="px-4 py-2.5"><Badge variant="palette" className={domainBadgeClass(d.slug)}>{d.slug}</Badge></td>
                    <td className="px-4 py-2.5">
                      <div className="font-medium">{d.name}</div>
                      <div className="text-[11px] text-slate-500">{d.description}</div>
                    </td>
                    <td className="px-4 py-2.5 text-slate-600 dark:text-slate-300">{d.default_owner_name ?? '—'}</td>
                    <td className="px-4 py-2.5 text-slate-600 dark:text-slate-300">{d.default_steward_name ?? '—'}</td>
                    <td className="px-4 py-2.5 text-right tabular-nums">{d.assets_count}</td>
                    <td className="px-4 py-2.5 text-right tabular-nums">{d.bindings_count}</td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={statusBadgeClass(d.is_active ? 'active' : 'inactive')}>{d.is_active ? 'active' : 'inactive'}</Badge>
                    </td>
                    <td className="px-4 py-2.5">
                      <div className="flex justify-end gap-1">
                        <Button size="icon" variant="ghost" title="Edit" onClick={() => openEditDomain(d)}>
                          <Pencil className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          size="icon"
                          variant="ghost"
                          title={d.is_active ? 'Deactivate' : 'Activate'}
                          disabled={toggleActive.isPending || (d.slug === 'default' && d.is_active)}
                          onClick={() => toggleActive.mutate(d)}
                        >
                          <Power className={`h-3.5 w-3.5 ${d.is_active ? 'text-emerald-600' : 'text-slate-400'}`} />
                        </Button>
                        <Button
                          size="icon"
                          variant="ghost"
                          title="Delete"
                          disabled={deleteDomain.isPending}
                          onClick={() => deleteDomain.mutate(d.id)}
                        >
                          <Trash2 className="h-3.5 w-3.5 text-rose-500" />
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>

      <Modal title={domainModal === 'edit' ? 'Edit Domain' : 'New Domain'} open={domainModal !== null} onClose={() => setDomainModal(null)}>
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Slug *</label>
            <Input
              value={domainForm.slug}
              disabled={domainModal === 'edit'}
              onChange={(e) => setDomainForm({ ...domainForm, slug: e.target.value.toLowerCase() })}
              placeholder="e.g. finance"
            />
            <p className="mt-1 text-[11px] text-slate-400">Lowercase letters, digits, underscores or dashes.</p>
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
            <Input value={domainForm.name} onChange={(e) => setDomainForm({ ...domainForm, name: e.target.value })} placeholder="e.g. Finance" />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Description</label>
            <Input value={domainForm.description} onChange={(e) => setDomainForm({ ...domainForm, description: e.target.value })} />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Default Owner</label>
              <SelectMenu
                value={domainForm.default_owner_user_id}
                onValueChange={(v) => setDomainForm({ ...domainForm, default_owner_user_id: v })}
                ariaLabel="Default owner"
                options={[{ value: '', label: '—' }, ...(users.data?.users ?? []).map((u) => ({ value: u.id, label: u.display_name }))]}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Default Steward</label>
              <SelectMenu
                value={domainForm.default_steward_user_id}
                onValueChange={(v) => setDomainForm({ ...domainForm, default_steward_user_id: v })}
                ariaLabel="Default steward"
                options={[{ value: '', label: '—' }, ...(users.data?.users ?? []).map((u) => ({ value: u.id, label: u.display_name }))]}
              />
            </div>
          </div>
          {domainError && <p className="text-sm text-rose-600">{domainError}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setDomainModal(null)}>Cancel</Button>
            <Button
              disabled={createDomain.isPending || patchDomain.isPending || !domainForm.name.trim() || (domainModal === 'create' && !domainForm.slug.trim())}
              onClick={() => (domainModal === 'edit' ? patchDomain.mutate() : createDomain.mutate())}
            >
              {domainModal === 'edit' ? 'Save' : 'Create'}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}