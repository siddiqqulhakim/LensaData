import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { ArrowLeft, FileCheck2, Pencil, Plus, Trash2, TriangleAlert } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { SearchableCombobox, SelectMenu } from '@/components/ui/pickers'
import {
  domainBadgeClass,
  glossaryStatusBadgeClass,
  requestTypeLabel,
  tagColorBadgeClass,
  tagColorDotClass,
  typeBadgeClass,
} from '@/lib/badges'
import { formatDateTime, relativeTime } from '@/lib/utils'
import Modal from '@/components/modal'
import { useToast } from '@/hooks/use-toast'
import { ForbiddenPage } from '@/pages/errors'

export default function GlossaryDetailPage() {
  const { id } = useParams<{ id: string }>()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const toast = useToast()
  const canWrite = useHasPermissionAnywhere('metadata:write')
  const canAdmin = usePermission('admin:manage')
  const canManage = canWrite || canAdmin

  const [error, setError] = useState<string | null>(null)
  const [editMode, setEditMode] = useState<'direct' | 'propose' | null>(null)
  const [deleteOpen, setDeleteOpen] = useState(false)
  const [linkOpen, setLinkOpen] = useState(false)
  const [editForm, setEditForm] = useState<{
    name: string
    definition: string
    synonyms: string
    group_id: string
    status: string
    owner_user_id: string
    steward_user_id: string
  }>({
    name: '',
    definition: '',
    synonyms: '',
    group_id: '',
    status: 'approved',
    owner_user_id: '',
    steward_user_id: '',
  })
  const [linkForm, setLinkForm] = useState<{ asset_id: string; column_name: string }>({ asset_id: '', column_name: '' })

  const detail = useQuery({
    queryKey: ['glossary-term', id],
    queryFn: () => api.glossaryTerm(id!),
    enabled: Boolean(id),
    retry: false,
  })
  const groupsQuery = useQuery({
    queryKey: ['glossary-groups'],
    queryFn: api.glossaryGroups,
    enabled: canManage,
    staleTime: 2 * 60_000,
    retry: false,
  })
  const users = useQuery({
    queryKey: ['governance-users'],
    queryFn: api.governanceUsers,
    enabled: canManage,
    staleTime: 5 * 60_000,
    retry: false,
  })
  const assets = useQuery({
    queryKey: ['catalog-assets-link-picker'],
    queryFn: () => api.catalogAssets({ limit: 100 }),
    enabled: canManage && linkOpen,
    retry: false,
  })

  const refresh = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['glossary-term', id] }),
      queryClient.invalidateQueries({ queryKey: ['glossary-terms'] }),
      queryClient.invalidateQueries({ queryKey: ['glossary-groups'] }),
    ])
  }

  const directUpdate = useMutation({
    mutationFn: () =>
      api.glossaryTermPatch(id!, {
        name: editForm.name.trim(),
        definition: editForm.definition.trim(),
        synonyms: editForm.synonyms.split(',').map((s) => s.trim()).filter(Boolean),
        group_id: editForm.group_id || null,
        status: editForm.status,
        owner_user_id: editForm.owner_user_id || null,
        steward_user_id: editForm.steward_user_id || null,
      }),
    onSuccess: async () => {
      setEditMode(null)
      setError(null)
      toast.success('Glossary term updated.')
      await refresh()
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const deleteTerm = useMutation({
    mutationFn: () => api.glossaryTermDelete(id!),
    onSuccess: async () => {
      await refresh()
      toast.success('Glossary term deleted.')
      navigate('/glossary')
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const proposeUpdate = useMutation({
    mutationFn: () => {
      const body: Record<string, unknown> = {
        base_version: detail.data!.term.version,
        name: editForm.name.trim(),
        definition: editForm.definition.trim(),
        synonyms: editForm.synonyms.split(',').map((s) => s.trim()).filter(Boolean),
      }
      if (editForm.owner_user_id) body.owner_user_id = editForm.owner_user_id
      if (editForm.steward_user_id) body.steward_user_id = editForm.steward_user_id
      return api.glossaryProposeUpdate(id!, body)
    },
    onSuccess: async (res) => {
      setEditMode(null)
      await refresh()
      toast.info('Update submitted for approval.')
      navigate(`/approvals/${res.request_id}`)
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const proposeDeprecate = useMutation({
    mutationFn: () => api.glossaryProposeDeprecate(id!, detail.data!.term.version),
    onSuccess: async (res) => {
      toast.info('Deprecation submitted for approval.')
      await refresh()
      navigate(`/approvals/${res.request_id}`)
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const addLink = useMutation({
    mutationFn: () => api.glossaryAddLink(id!, { asset_id: linkForm.asset_id, column_name: linkForm.column_name.trim() || null }),
    onSuccess: async () => {
      setLinkOpen(false)
      setLinkForm({ asset_id: '', column_name: '' })
      setError(null)
      toast.success('Link added.')
      await refresh()
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const removeLink = useMutation({
    mutationFn: (linkId: string) => api.glossaryRemoveLink(id!, linkId),
    onSuccess: async () => {
      toast.success('Link removed.')
      await refresh()
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  if (detail.isError && detail.error instanceof ApiError && detail.error.status === 403) return <ForbiddenPage />
  if (detail.isLoading) {
    return (
      <div className="animate-pulse space-y-4">
        <div className="h-4 w-40 rounded bg-slate-200 dark:bg-slate-800" />
        <div className="h-48 rounded-xl bg-slate-100 dark:bg-slate-800/60" />
        <div className="h-32 rounded-xl bg-slate-100 dark:bg-slate-800/60" />
      </div>
    )
  }
  if (!detail.data) {
    return (
      <div className="space-y-4">
        <Link to="/glossary" className="text-sm text-emerald-700 hover:underline dark:text-emerald-400">
          ← Back to Glossary
        </Link>
        <Card>
          <CardContent className="flex items-center gap-2 p-6 text-sm text-rose-600">
            <TriangleAlert className="h-4 w-4" /> Term not found.
          </CardContent>
        </Card>
      </div>
    )
  }

  const { term, links, pending_approvals } = detail.data
  const openEditModal = (mode: 'direct' | 'propose') => {
    setEditForm({
      name: term.name,
      definition: term.definition,
      synonyms: term.synonyms.join(', '),
      group_id: term.group_id ?? '',
      status: term.status,
      owner_user_id: term.owner_user_id ?? '',
      steward_user_id: term.steward_user_id ?? '',
    })
    setError(null)
    setEditMode(mode)
  }

  return (
    <div className="space-y-5">
      <Link to="/glossary" className="inline-flex items-center gap-1 text-sm text-emerald-700 hover:underline dark:text-emerald-400">
        <ArrowLeft className="h-4 w-4" /> Back to Glossary
      </Link>

      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
              <CardTitle className="text-xl">{term.name}</CardTitle>
              <div className="mt-1 font-mono text-xs text-slate-500">{term.slug}</div>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              {term.group_name && (
                <Badge variant="palette" className={tagColorBadgeClass(term.group_color_key ?? 'blue')}>
                  {term.group_name}
                </Badge>
              )}
              <Badge variant="palette" className={domainBadgeClass(term.domain_slug)}>
                {term.domain_name || term.domain_slug}
              </Badge>
              <Badge variant="palette" className={glossaryStatusBadgeClass(term.status)}>
                {term.status}
              </Badge>
              <Badge variant="outline">v{term.version}</Badge>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          <p className="text-sm text-slate-700 dark:text-slate-300">{term.definition}</p>
          {term.synonyms.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {term.synonyms.map((s) => (
                <Badge key={s} variant="secondary">{s}</Badge>
              ))}
            </div>
          )}
          <div className="flex flex-wrap gap-x-6 gap-y-2 text-xs text-slate-500">
            <span>Owner: <span className="font-medium text-slate-700 dark:text-slate-300">{term.owner_name ?? '—'}</span></span>
            <span>Steward: <span className="font-medium text-slate-700 dark:text-slate-300">{term.steward_name ?? '—'}</span></span>
            <span>Updated: <span title={formatDateTime(term.updated_at)}>{relativeTime(term.updated_at)}</span></span>
          </div>
          {canManage && (
            <div className="flex flex-wrap gap-2 pt-1">
              <Button size="sm" onClick={() => openEditModal('direct')}>
                <Pencil className="h-3.5 w-3.5" /> Edit Term
              </Button>
              <Button size="sm" variant="outline" onClick={() => openEditModal('propose')}>
                <FileCheck2 className="h-3.5 w-3.5" /> Propose Update
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={proposeDeprecate.isPending || term.status === 'deprecated'}
                onClick={() => proposeDeprecate.mutate()}
              >
                Propose Deprecation
              </Button>
              <Button size="sm" variant="outline" onClick={() => setDeleteOpen(true)}>
                <Trash2 className="h-3.5 w-3.5 text-rose-500" /> Delete
              </Button>
            </div>
          )}
          {error && <p className="text-sm text-rose-600">{error}</p>}
        </CardContent>
      </Card>

      {pending_approvals.length > 0 && (
        <Card>
          <CardHeader><CardTitle className="text-base">Pending approvals</CardTitle></CardHeader>
          <CardContent className="px-6 pb-3 pt-0">
            <div className="divide-y divide-slate-100 dark:divide-slate-800">
              {pending_approvals.map((p) => (
                <Link
                  key={p.id}
                  to={`/approvals/${p.id}`}
                  className="-mx-2 flex items-center justify-between rounded-md px-2 py-2.5 text-sm hover:bg-slate-50 dark:hover:bg-slate-800/50"
                >
                  <span className="font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                    {requestTypeLabel(p.request_type)}
                  </span>
                  <span className="text-xs text-slate-500">{p.status} · {p.requested_by_name ?? ''}</span>
                </Link>
              ))}
            </div>
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0">
          <CardTitle className="text-base">Linked Assets &amp; Columns ({links.length})</CardTitle>
          {canManage && (
            <Button size="sm" variant="outline" onClick={() => { setError(null); setLinkOpen(true) }}>
              <Plus className="h-3.5 w-3.5" /> Add link
            </Button>
          )}
        </CardHeader>
        <CardContent className="p-0">
          {links.length === 0 && <p className="px-6 pb-6 text-sm text-slate-500">No linked assets yet.</p>}
          <div className="divide-y divide-slate-100 border-t border-slate-100 dark:divide-slate-800 dark:border-slate-800">
            {links.map((l) => (
              <div key={l.id} className="flex flex-wrap items-center justify-between gap-2 px-6 py-2.5">
                <div className="min-w-0">
                  <Link
                    to={`/discover/assets/${l.asset_id}`}
                    className="text-sm font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                  >
                    {l.asset_name}
                  </Link>
                  <div className="truncate font-mono text-[11px] text-slate-500">{l.asset_key}</div>
                </div>
                <div className="flex items-center gap-1.5">
                  {l.column_name && <Badge variant="palette" className={typeBadgeClass('view')}>{l.column_name}</Badge>}
                  {canManage && (
                    <Button size="icon" variant="ghost" onClick={() => removeLink.mutate(l.id)} aria-label="Remove link">
                      <Trash2 className="h-4 w-4 text-rose-500" />
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </CardContent>
      </Card>

      <Modal
        title={editMode === 'direct' ? 'Edit Glossary Term' : 'Propose Term Update'}
        open={editMode !== null}
        onClose={() => setEditMode(null)}
      >
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Name</label>
            <Input value={editForm.name} onChange={(e) => setEditForm({ ...editForm, name: e.target.value })} />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Definition</label>
            <textarea
              value={editForm.definition}
              onChange={(e) => setEditForm({ ...editForm, definition: e.target.value })}
              rows={3}
              className="w-full rounded-md border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900"
            />
          </div>
          {editMode === 'direct' && (
            <div className="grid grid-cols-2 gap-2">
              <div>
                <label className="mb-1 block text-xs font-medium text-slate-500">Glossary Group</label>
                <SelectMenu
                  value={editForm.group_id}
                  onValueChange={(v) => setEditForm({ ...editForm, group_id: v })}
                  ariaLabel="Glossary Group"
                  className="w-full"
                  options={(groupsQuery.data?.groups ?? []).map((g) => ({
                    value: g.id,
                    label: g.name,
                    badge: <span className={`inline-block h-2 w-2 rounded-full ${tagColorDotClass(g.color_key)}`} />,
                  }))}
                />
              </div>
              <div>
                <label className="mb-1 block text-xs font-medium text-slate-500">Status</label>
                <SelectMenu
                  value={editForm.status}
                  onValueChange={(v) => setEditForm({ ...editForm, status: v })}
                  ariaLabel="Status"
                  className="w-full"
                  options={[
                    { value: 'approved', label: 'approved' },
                    { value: 'draft', label: 'draft' },
                    { value: 'deprecated', label: 'deprecated' },
                  ]}
                />
              </div>
            </div>
          )}
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Synonyms (comma-separated)</label>
            <Input value={editForm.synonyms} onChange={(e) => setEditForm({ ...editForm, synonyms: e.target.value })} />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Owner</label>
              <SearchableCombobox
                value={editForm.owner_user_id}
                onValueChange={(v) => setEditForm({ ...editForm, owner_user_id: v })}
                ariaLabel="Owner"
                allowClear
                options={[{ value: '', label: '—' }, ...(users.data?.users ?? []).map((u) => ({ value: u.id, label: u.display_name }))]}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Steward</label>
              <SearchableCombobox
                value={editForm.steward_user_id}
                onValueChange={(v) => setEditForm({ ...editForm, steward_user_id: v })}
                ariaLabel="Steward"
                allowClear
                options={[{ value: '', label: '—' }, ...(users.data?.users ?? []).map((u) => ({ value: u.id, label: u.display_name }))]}
              />
            </div>
          </div>
          {editMode === 'propose' && (
            <p className="text-xs text-slate-500">Base version: v{term.version}. Update requires steward then owner approval.</p>
          )}
          {error && <p className="text-sm text-red-600">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setEditMode(null)}>Cancel</Button>
            <Button
              disabled={directUpdate.isPending || proposeUpdate.isPending}
              onClick={() => (editMode === 'direct' ? directUpdate.mutate() : proposeUpdate.mutate())}
            >
              {editMode === 'direct' ? 'Save' : 'Submit'}
            </Button>
          </div>
        </div>
      </Modal>

      <Modal title="Delete Glossary Term" open={deleteOpen} onClose={() => setDeleteOpen(false)}>
        <div className="space-y-3">
          <p className="text-sm text-slate-600 dark:text-slate-300">
            Delete glossary term <span className="font-semibold">{term.name}</span>? All asset links to this term will also be removed.
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setDeleteOpen(false)}>Cancel</Button>
            <Button variant="destructive" disabled={deleteTerm.isPending} onClick={() => deleteTerm.mutate()}>
              Delete
            </Button>
          </div>
        </div>
      </Modal>

      <Modal title="Link Asset" open={linkOpen} onClose={() => setLinkOpen(false)}>
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Asset</label>
            <SelectMenu
              value={linkForm.asset_id}
              onValueChange={(v) => setLinkForm({ ...linkForm, asset_id: v })}
              ariaLabel="Asset"
              placeholder="Select asset…"
              options={[{ value: '', label: 'Select asset…' }, ...(assets.data?.assets ?? []).map((a) => ({ value: a.id, label: `${a.name} (${a.asset_key})` }))]}
            />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Column (optional)</label>
            <Input value={linkForm.column_name} onChange={(e) => setLinkForm({ ...linkForm, column_name: e.target.value })} placeholder="e.g. order_id" />
          </div>
          {error && <p className="text-sm text-red-600">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setLinkOpen(false)}>Cancel</Button>
            <Button disabled={!linkForm.asset_id || addLink.isPending} onClick={() => addLink.mutate()}>Link</Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
