import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from 'react-router-dom'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { Tag, TagGroup } from '@/api/client'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { SelectMenu, TagChip } from '@/components/ui/pickers'
import { TAG_COLOR_KEYS, tagColorBadgeClass, tagColorDotClass } from '@/lib/badges'
import { useToast } from '@/hooks/use-toast'
import Modal from '@/components/modal'
import { ForbiddenPage } from '@/pages/errors'

export default function TagsPage() {
  const canRead = useHasPermissionAnywhere('metadata:read')
  const canWrite = useHasPermissionAnywhere('metadata:write')
  const canAdmin = usePermission('admin:manage')
  const canManage = canWrite || canAdmin
  const toast = useToast()
  const navigate = useNavigate()
  const qc = useQueryClient()

  const [selectedGroupId, setSelectedGroupId] = useState<string>('')
  const [groupModal, setGroupModal] = useState<'create' | 'edit' | null>(null)
  const [groupForm, setGroupForm] = useState({ slug: '', name: '', description: '', mutually_exclusive: false, sort_order: 100 })
  const [groupError, setGroupError] = useState<string | null>(null)

  const [tagModal, setTagModal] = useState<'create' | 'edit' | null>(null)
  const [editTag, setEditTag] = useState<Tag | null>(null)
  const [tagForm, setTagForm] = useState({ name: '', slug: '', description: '', color_key: 'slate' })
  const [tagError, setTagError] = useState<string | null>(null)

  const groups = useQuery({ queryKey: ['tag-groups'], queryFn: api.tagGroups, enabled: canRead, staleTime: 5 * 60_000, retry: false })

  const allGroups: TagGroup[] = useMemo(() => groups.data?.groups ?? [], [groups.data])
  const selectedGroup = allGroups.find((g) => g.id === selectedGroupId) ?? allGroups[0] ?? null

  useEffect(() => {
    if (!selectedGroupId && allGroups.length > 0) setSelectedGroupId(allGroups[0].id)
  }, [allGroups, selectedGroupId])

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: ['tag-groups'] })
  }

  const createGroup = useMutation({
    mutationFn: () =>
      api.tagGroupCreate({
        slug: groupForm.slug.trim().toLowerCase() || undefined,
        name: groupForm.name.trim(),
        description: groupForm.description.trim(),
        mutually_exclusive: groupForm.mutually_exclusive,
        sort_order: groupForm.sort_order,
      }),
    onSuccess: async (g) => {
      setGroupModal(null)
      setGroupError(null)
      setSelectedGroupId(g.id)
      toast.success('Tag group created.')
      await refresh()
    },
    onError: (err) => setGroupError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const patchGroup = useMutation({
    mutationFn: () =>
      api.tagGroupPatch(selectedGroup!.id, {
        name: groupForm.name.trim(),
        description: groupForm.description.trim(),
        mutually_exclusive: groupForm.mutually_exclusive,
        sort_order: groupForm.sort_order,
      }),
    onSuccess: async () => {
      setGroupModal(null)
      setGroupError(null)
      toast.success('Tag group updated.')
      await refresh()
    },
    onError: (err) => setGroupError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const deleteGroup = useMutation({
    mutationFn: (id: string) => api.tagGroupDelete(id),
    onSuccess: async () => {
      setSelectedGroupId('')
      toast.success('Tag group deleted.')
      await refresh()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const createTag = useMutation({
    mutationFn: () =>
      api.tagCreate({
        group_id: selectedGroup!.id,
        name: tagForm.name.trim(),
        slug: tagForm.slug.trim().toLowerCase() || undefined,
        description: tagForm.description.trim(),
        color_key: tagForm.color_key,
      }),
    onSuccess: async () => {
      setTagModal(null)
      setTagError(null)
      toast.success('Tag created.')
      await refresh()
    },
    onError: (err) => setTagError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const patchTag = useMutation({
    mutationFn: () =>
      api.tagPatch(editTag!.id, {
        name: tagForm.name.trim(),
        description: tagForm.description.trim(),
        color_key: tagForm.color_key,
      }),
    onSuccess: async () => {
      setTagModal(null)
      setEditTag(null)
      setTagError(null)
      toast.success('Tag updated.')
      await refresh()
    },
    onError: (err) => setTagError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const deleteTag = useMutation({
    mutationFn: (id: string) => api.tagDelete(id),
    onSuccess: async () => {
      toast.success('Tag deleted.')
      await refresh()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const openCreateGroup = () => {
    setGroupForm({ slug: '', name: '', description: '', mutually_exclusive: false, sort_order: 100 })
    setGroupError(null)
    setGroupModal('create')
  }
  const openEditGroup = (g: TagGroup) => {
    setGroupForm({ slug: g.slug, name: g.name, description: g.description ?? '', mutually_exclusive: g.mutually_exclusive, sort_order: g.sort_order ?? 100 })
    setGroupError(null)
    setGroupModal('edit')
  }
  const openCreateTag = () => {
    setEditTag(null)
    setTagForm({ name: '', slug: '', description: '', color_key: 'slate' })
    setTagError(null)
    setTagModal('create')
  }
  const openEditTag = (t: Tag) => {
    setEditTag(t)
    setTagForm({ name: t.name, slug: t.slug, description: t.description ?? '', color_key: t.color_key ?? 'slate' })
    setTagError(null)
    setTagModal('edit')
  }

  const tags = useMemo(() => selectedGroup?.tags ?? [], [selectedGroup])

  if (!canRead) return <ForbiddenPage />

  const totalTags = allGroups.reduce((n, g) => n + (g.tags?.length ?? 0), 0)

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Tags</h1>
          <p className="text-sm text-slate-500">Manage tag groups and tags used to classify assets and columns (Tags + Glossary).</p>
        </div>
        {canManage && (
          <Button onClick={openCreateGroup}><Plus className="h-4 w-4" /> New Group</Button>
        )}
      </div>

      <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
        {/* Left: tag groups */}
        <div className="lg:col-span-4">
          <Card>
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
              <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">Tag Groups</CardTitle>
              <span className="text-[11px] text-slate-400">{allGroups.length} groups · {totalTags} tags</span>
            </CardHeader>
            <CardContent className="p-0">
              <div className="divide-y divide-slate-100 dark:divide-slate-800">
                {groups.isLoading && <p className="px-4 py-4 text-xs text-slate-500">Loading groups…</p>}
                {allGroups.map((g) => {
                  const active = selectedGroup?.id === g.id
                  return (
                    <button
                      key={g.id}
                      type="button"
                      onClick={() => setSelectedGroupId(g.id)}
                      className={`flex w-full items-start justify-between gap-2 border-l-2 px-4 py-3 text-left transition-colors ${
                        active
                          ? 'border-l-emerald-500 bg-emerald-50/60 dark:bg-emerald-950/20'
                          : 'border-l-transparent hover:bg-slate-50 dark:hover:bg-slate-800/40'
                      }`}
                    >
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-sm font-semibold">{g.name}</span>
                          {g.mutually_exclusive && (
                            <Badge variant="palette" className="border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300 !px-1.5 !py-0 !text-[10px]">
                              Exclusive
                            </Badge>
                          )}
                          {g.slug === 'dbt' || g.is_system ? (
                            <span className="text-[10px] text-slate-400">system</span>
                          ) : null}
                        </div>
                        <div className="mt-0.5 line-clamp-2 text-[11px] text-slate-500">{g.description || g.slug}</div>
                        <div className="mt-1 text-[11px] text-slate-400">{g.tags?.length ?? 0} tags · {g.usage_count ?? 0} assignments</div>
                      </div>
                    </button>
                  )
                })}
              </div>
            </CardContent>
          </Card>
        </div>

        {/* Right: tags in selected group */}
        <div className="lg:col-span-8">
          {selectedGroup ? (
            <Card>
              <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2 space-y-0 pb-3">
                <div className="min-w-0">
                  <CardTitle className="flex flex-wrap items-center gap-2 text-base">
                    {selectedGroup.name}
                    {selectedGroup.mutually_exclusive && (
                      <Badge variant="palette" className="border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
                        Mutually exclusive
                      </Badge>
                    )}
                  </CardTitle>
                  <div className="mt-1 text-xs text-slate-500">{selectedGroup.description || selectedGroup.slug}</div>
                </div>
                {canManage && (
                  <div className="flex flex-wrap gap-1.5">
                    <Button size="sm" variant="outline" onClick={() => openEditGroup(selectedGroup)}>
                      <Pencil className="h-3.5 w-3.5" /> Edit group
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={selectedGroup.is_system || deleteGroup.isPending}
                      title={selectedGroup.is_system ? 'System groups cannot be deleted' : 'Delete group'}
                      onClick={() => deleteGroup.mutate(selectedGroup.id)}
                    >
                      <Trash2 className="h-3.5 w-3.5 text-rose-500" /> Delete
                    </Button>
                    <Button size="sm" onClick={openCreateTag}>
                      <Plus className="h-3.5 w-3.5" /> New Tag
                    </Button>
                  </div>
                )}
              </CardHeader>
              <CardContent className="p-0">
                <div className="overflow-x-auto">
                  <table className="w-full text-sm">
                    <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                      <tr>
                        <th className="px-4 py-2.5 font-medium">Tag</th>
                        <th className="px-4 py-2.5 font-medium">FQN</th>
                        <th className="px-4 py-2.5 font-medium">Description</th>
                        <th className="px-4 py-2.5 font-medium">Source</th>
                        <th className="px-4 py-2.5 text-right font-medium">Usage</th>
                        {canManage && <th className="px-4 py-2.5 text-right font-medium">Actions</th>}
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                      {tags.length === 0 && (
                        <tr><td colSpan={canManage ? 6 : 5} className="px-4 py-10 text-center text-sm text-slate-500">No tags in this group yet.</td></tr>
                      )}
                      {tags.map((t) => (
                        <tr
                          key={t.id}
                          onClick={() => navigate(`/explore?tag=${encodeURIComponent(t.fqn)}`)}
                          className="cursor-pointer hover:bg-slate-50 dark:hover:bg-slate-800/40"
                        >
                          <td className="px-4 py-2.5">
                            <TagChip
                              tag={{ name: t.name, fqn: t.fqn, group_name: selectedGroup.name, group_slug: selectedGroup.slug, color_key: t.color_key, description: t.description }}
                              className="!text-xs"
                              linkTo={`/explore?tag=${encodeURIComponent(t.fqn)}`}
                            />
                          </td>
                          <td className="px-4 py-2.5 font-mono text-[11px] text-slate-500">{t.fqn}</td>
                          <td className="max-w-[240px] truncate px-4 py-2.5 text-xs text-slate-600 dark:text-slate-300">{t.description || '—'}</td>
                          <td className="px-4 py-2.5">
                            <Badge variant="secondary">{t.source || 'manual'}</Badge>
                          </td>
                          <td className="px-4 py-2.5 text-right">
                            <button
                              type="button"
                              onClick={(e) => { e.stopPropagation(); navigate(`/explore?tag=${encodeURIComponent(t.fqn)}`) }}
                              className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                              title={`View assets tagged ${t.fqn}`}
                            >
                              {t.usage_count ?? 0}
                            </button>
                          </td>
                          {canManage && (
                            <td className="px-4 py-2.5">
                              <div className="flex justify-end gap-1">
                                <Button size="icon" variant="ghost" title="Edit tag" onClick={(e) => { e.stopPropagation(); openEditTag(t) }}>
                                  <Pencil className="h-3.5 w-3.5" />
                                </Button>
                                <Button size="icon" variant="ghost" title="Delete tag" onClick={(e) => { e.stopPropagation(); deleteTag.mutate(t.id) }}>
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
              </CardContent>
            </Card>
          ) : (
            <Card><CardContent className="p-8 text-center text-sm text-slate-500">Select a tag group to view its tags.</CardContent></Card>
          )}
        </div>
      </div>

      {/* Group modal */}
      <Modal title={groupModal === 'edit' ? 'Edit Tag Group' : 'New Tag Group'} open={groupModal !== null} onClose={() => setGroupModal(null)}>
        <div className="space-y-3">
          {groupModal === 'create' && (
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Slug</label>
              <Input value={groupForm.slug} onChange={(e) => setGroupForm({ ...groupForm, slug: e.target.value.toLowerCase() })} placeholder="e.g. domain" />
              <p className="mt-1 text-[11px] text-slate-400">Lowercase letters, digits, underscores or dashes. Auto-derived from name when empty.</p>
            </div>
          )}
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
            <Input value={groupForm.name} onChange={(e) => setGroupForm({ ...groupForm, name: e.target.value })} placeholder="e.g. Domain" />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Description</label>
            <Input value={groupForm.description} onChange={(e) => setGroupForm({ ...groupForm, description: e.target.value })} />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <label className="flex cursor-pointer items-center gap-2 rounded-md border border-slate-200 p-2 text-xs dark:border-slate-700">
              <input type="checkbox" checked={groupForm.mutually_exclusive} onChange={(e) => setGroupForm({ ...groupForm, mutually_exclusive: e.target.checked })} />
              Mutually exclusive (only one tag per target)
            </label>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Sort order</label>
              <Input type="number" value={groupForm.sort_order} onChange={(e) => setGroupForm({ ...groupForm, sort_order: Number(e.target.value) })} />
            </div>
          </div>
          {groupError && <p className="text-sm text-rose-600">{groupError}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setGroupModal(null)}>Cancel</Button>
            <Button
              disabled={!groupForm.name.trim() || createGroup.isPending || patchGroup.isPending}
              onClick={() => (groupModal === 'edit' ? patchGroup.mutate() : createGroup.mutate())}
            >
              {groupModal === 'edit' ? 'Save' : 'Create'}
            </Button>
          </div>
        </div>
      </Modal>

      {/* Tag modal */}
      <Modal title={tagModal === 'edit' ? `Edit Tag — ${editTag?.name ?? ''}` : `New Tag — ${selectedGroup?.name ?? ''}`} open={tagModal !== null} onClose={() => setTagModal(null)}>
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
            <Input value={tagForm.name} onChange={(e) => setTagForm({ ...tagForm, name: e.target.value })} placeholder="e.g. Finance" />
          </div>
          {tagModal === 'create' && (
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Slug</label>
              <Input value={tagForm.slug} onChange={(e) => setTagForm({ ...tagForm, slug: e.target.value.toLowerCase() })} placeholder="auto from name" />
            </div>
          )}
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Description</label>
            <Input value={tagForm.description} onChange={(e) => setTagForm({ ...tagForm, description: e.target.value })} />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Color</label>
            <SelectMenu
              value={tagForm.color_key}
              onValueChange={(v) => setTagForm({ ...tagForm, color_key: v })}
              ariaLabel="Tag color"
              className="w-full"
              options={TAG_COLOR_KEYS.map((c) => ({
                value: c,
                label: c,
                badge: <span className={`inline-block h-2.5 w-2.5 rounded-full ${tagColorDotClass(c)}`} />,
              }))}
            />
            <div className="mt-2">
              <span className="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium" style={{}}>
                <TagChip tag={{ name: tagForm.name || 'preview', fqn: `${selectedGroup?.slug ?? 'group'}.tag`, group_name: selectedGroup?.name ?? 'Group', group_slug: selectedGroup?.slug ?? 'group', color_key: tagForm.color_key }} />
                <span className="sr-only">preview</span>
              </span>
            </div>
          </div>
          {tagError && <p className="text-sm text-rose-600">{tagError}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setTagModal(null)}>Cancel</Button>
            <Button
              disabled={!tagForm.name.trim() || createTag.isPending || patchTag.isPending}
              onClick={() => (tagModal === 'edit' ? patchTag.mutate() : createTag.mutate())}
            >
              {tagModal === 'edit' ? 'Save' : 'Create'}
            </Button>
          </div>
        </div>
      </Modal>

      {/* keep imports used */}
      <span className="hidden">{tagColorBadgeClass('slate')}</span>
    </div>
  )
}