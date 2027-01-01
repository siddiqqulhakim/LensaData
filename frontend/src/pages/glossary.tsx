import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { BookOpen, FileCheck2, Layers, Pencil, Plus, Search, Trash2, TriangleAlert } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { GlossaryGroup, GlossaryTerm, GlossaryTermCreate } from '@/api/client'
import { useAuth, useHasPermissionAnywhere, usePermission } from '@/hooks/auth'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { useToast } from '@/hooks/use-toast'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import {
  TAG_COLOR_KEYS,
  domainBadgeClass,
  glossaryStatusBadgeClass,
  tagColorBadgeClass,
  tagColorDotClass,
} from '@/lib/badges'
import Modal from '@/components/modal'
import { ForbiddenPage } from '@/pages/errors'

const ALL_GROUPS_ID = '__all__'

export default function GlossaryPage() {
  const { me } = useAuth()
  const canRead = useHasPermissionAnywhere('metadata:read')
  const canWrite = useHasPermissionAnywhere('metadata:write')
  const canAdmin = usePermission('admin:manage')
  const canManage = canWrite || canAdmin
  const readDomains = me?.domain_permissions.filter((d) => d.permissions.includes('metadata:read')) ?? []
  const writableDomains = me?.domain_permissions.filter((d) => d.permissions.includes('metadata:write')) ?? []

  const qc = useQueryClient()
  const toast = useToast()

  const [selectedGroupId, setSelectedGroupId] = useState<string>(ALL_GROUPS_ID)
  const [qInput, setQInput] = useState('')
  const q = useDebouncedValue(qInput.trim(), 300)
  const [domainFilter, setDomainFilter] = useState('')
  const [statusFilter, setStatusFilter] = useState('')

  // Group modal state
  const [groupModal, setGroupModal] = useState<'create' | 'edit' | null>(null)
  const [groupForm, setGroupForm] = useState({ slug: '', name: '', description: '', color_key: 'blue', sort_order: 100 })
  const [groupError, setGroupError] = useState<string | null>(null)

  // Term modal state
  const [termModal, setTermModal] = useState<'create_direct' | 'propose' | 'edit' | null>(null)
  const [editingTerm, setEditingTerm] = useState<GlossaryTerm | null>(null)
  const [termError, setTermError] = useState<string | null>(null)
  const [synonymsCsv, setSynonymsCsv] = useState('')
  const [termForm, setTermForm] = useState<{
    name: string
    slug: string
    definition: string
    domain: string
    group_id: string
    status: string
  }>({
    name: '',
    slug: '',
    definition: '',
    domain: readDomains[0]?.domain_slug ?? 'default',
    group_id: '',
    status: 'approved',
  })

  const [confirmDeleteTerm, setConfirmDeleteTerm] = useState<GlossaryTerm | null>(null)

  const groupsQuery = useQuery({
    queryKey: ['glossary-groups'],
    queryFn: api.glossaryGroups,
    enabled: canRead,
    retry: false,
  })

  const allGroups: GlossaryGroup[] = useMemo(() => groupsQuery.data?.groups ?? [], [groupsQuery.data])
  const selectedGroup = selectedGroupId === ALL_GROUPS_ID ? null : (allGroups.find((g) => g.id === selectedGroupId) ?? null)

  const termsQuery = useQuery({
    queryKey: ['glossary-terms', q, domainFilter, statusFilter, selectedGroup?.id ?? ''],
    queryFn: () =>
      api.glossaryTerms({
        q: q || undefined,
        domain: domainFilter || undefined,
        status: statusFilter || undefined,
        group: selectedGroup?.id || undefined,
        limit: 100,
      }),
    enabled: canRead,
    retry: false,
  })

  const refreshAll = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: ['glossary-groups'] }),
      qc.invalidateQueries({ queryKey: ['glossary-terms'] }),
    ])
  }

  // Group mutations
  const createGroup = useMutation({
    mutationFn: () =>
      api.glossaryGroupCreate({
        slug: groupForm.slug.trim().toLowerCase() || undefined,
        name: groupForm.name.trim(),
        description: groupForm.description.trim(),
        color_key: groupForm.color_key,
        sort_order: groupForm.sort_order,
      }),
    onSuccess: async (g) => {
      setGroupModal(null)
      setGroupError(null)
      setSelectedGroupId(g.id)
      toast.success('Glossary group created.')
      await refreshAll()
    },
    onError: (err) => setGroupError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const patchGroup = useMutation({
    mutationFn: () =>
      api.glossaryGroupPatch(selectedGroup!.id, {
        name: groupForm.name.trim(),
        description: groupForm.description.trim(),
        color_key: groupForm.color_key,
        sort_order: groupForm.sort_order,
      }),
    onSuccess: async () => {
      setGroupModal(null)
      setGroupError(null)
      toast.success('Glossary group updated.')
      await refreshAll()
    },
    onError: (err) => setGroupError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const deleteGroup = useMutation({
    mutationFn: (id: string) => api.glossaryGroupDelete(id),
    onSuccess: async () => {
      setSelectedGroupId(ALL_GROUPS_ID)
      toast.success('Glossary group deleted.')
      await refreshAll()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  // Term mutations
  const createTerm = useMutation({
    mutationFn: (body: GlossaryTermCreate) => api.glossaryCreate(body),
    onSuccess: async (_res, vars) => {
      setTermModal(null)
      setTermError(null)
      toast.success(vars.direct ? 'Glossary term created.' : 'Glossary term submitted for approval.')
      await refreshAll()
    },
    onError: (err) => setTermError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const patchTerm = useMutation({
    mutationFn: () =>
      api.glossaryTermPatch(editingTerm!.id, {
        name: termForm.name.trim(),
        definition: termForm.definition.trim(),
        domain: termForm.domain,
        group_id: termForm.group_id || null,
        status: termForm.status,
        synonyms: synonymsCsv.split(',').map((s) => s.trim()).filter(Boolean),
      }),
    onSuccess: async () => {
      setTermModal(null)
      setEditingTerm(null)
      setTermError(null)
      toast.success('Glossary term updated.')
      await refreshAll()
    },
    onError: (err) => setTermError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const deleteTerm = useMutation({
    mutationFn: (id: string) => api.glossaryTermDelete(id),
    onSuccess: async () => {
      setConfirmDeleteTerm(null)
      toast.success('Glossary term deleted.')
      await refreshAll()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  if (!canRead && readDomains.length === 0) return <ForbiddenPage />

  const defaultDomain = (writableDomains[0] ?? readDomains[0])?.domain_slug ?? 'default'
  const defaultGroupId = selectedGroup?.id ?? allGroups.find((g) => g.slug === 'general')?.id ?? allGroups[0]?.id ?? ''

  const openCreateGroup = () => {
    setGroupForm({ slug: '', name: '', description: '', color_key: 'blue', sort_order: 100 })
    setGroupError(null)
    setGroupModal('create')
  }

  const openEditGroup = (g: GlossaryGroup) => {
    setGroupForm({
      slug: g.slug,
      name: g.name,
      description: g.description ?? '',
      color_key: g.color_key ?? 'blue',
      sort_order: g.sort_order ?? 100,
    })
    setGroupError(null)
    setGroupModal('edit')
  }

  const openCreateTerm = (mode: 'create_direct' | 'propose') => {
    setEditingTerm(null)
    setTermForm({
      name: '',
      slug: '',
      definition: '',
      domain: defaultDomain,
      group_id: defaultGroupId,
      status: 'approved',
    })
    setSynonymsCsv('')
    setTermError(null)
    setTermModal(mode)
  }

  const openEditTerm = (t: GlossaryTerm) => {
    setEditingTerm(t)
    setTermForm({
      name: t.name,
      slug: t.slug,
      definition: t.definition,
      domain: t.domain_slug,
      group_id: t.group_id ?? defaultGroupId,
      status: t.status,
    })
    setSynonymsCsv((t.synonyms ?? []).join(', '))
    setTermError(null)
    setTermModal('edit')
  }

  const submitTerm = () => {
    if (!termForm.name.trim() || !termForm.definition.trim() || !termForm.domain) {
      setTermError('Name, definition, and domain are required.')
      return
    }
    if (termModal === 'edit') {
      patchTerm.mutate()
      return
    }
    const synonyms = synonymsCsv.split(',').map((s) => s.trim()).filter(Boolean)
    createTerm.mutate({
      name: termForm.name.trim(),
      slug: termForm.slug.trim().toLowerCase() || undefined,
      definition: termForm.definition.trim(),
      domain: termForm.domain,
      group_id: termForm.group_id || undefined,
      status: termModal === 'create_direct' ? termForm.status : undefined,
      direct: termModal === 'create_direct',
      synonyms,
    })
  }

  const terms = termsQuery.data?.terms ?? []
  const totalTermsAcrossGroups = allGroups.reduce((n, g) => n + (g.term_count ?? 0), 0)

  return (
    <div className="space-y-5">
      {/* Page Header */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Glossary</h1>
          <p className="text-sm text-slate-500">
            Organize business glossary terms into groups, manage terms directly, or submit proposals for approval.
          </p>
        </div>
        {canManage && (
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="outline" onClick={() => openCreateTerm('propose')}>
              <FileCheck2 className="h-4 w-4" /> Propose Term
            </Button>
            <Button onClick={openCreateGroup}>
              <Plus className="h-4 w-4" /> New Group
            </Button>
          </div>
        )}
      </div>

      {/* 2-Pane Grouped Layout (like Tags) */}
      <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
        {/* Left Pane: Glossary Groups */}
        <div className="lg:col-span-4">
          <Card>
            <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
              <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">
                Glossary Groups
              </CardTitle>
              <span className="text-[11px] text-slate-400">
                {allGroups.length} groups · {totalTermsAcrossGroups} terms
              </span>
            </CardHeader>
            <CardContent className="p-0">
              <div className="divide-y divide-slate-100 dark:divide-slate-800">
                {/* All Terms Row */}
                <button
                  type="button"
                  onClick={() => setSelectedGroupId(ALL_GROUPS_ID)}
                  className={`flex w-full items-start justify-between gap-2 border-l-2 px-4 py-3 text-left transition-colors ${
                    selectedGroupId === ALL_GROUPS_ID
                      ? 'border-l-emerald-500 bg-emerald-50/60 dark:bg-emerald-950/20'
                      : 'border-l-transparent hover:bg-slate-50 dark:hover:bg-slate-800/40'
                  }`}
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <Layers className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                      <span className="text-sm font-semibold">All Terms</span>
                    </div>
                    <div className="mt-0.5 text-[11px] text-slate-500">
                      View every glossary term across all groups
                    </div>
                    <div className="mt-1 text-[11px] text-slate-400">{totalTermsAcrossGroups} terms</div>
                  </div>
                </button>

                {groupsQuery.isLoading && (
                  <p className="px-4 py-4 text-xs text-slate-500">Loading glossary groups…</p>
                )}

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
                          <span className={`inline-block h-2.5 w-2.5 shrink-0 rounded-full ${tagColorDotClass(g.color_key)}`} />
                          <span className="text-sm font-semibold">{g.name}</span>
                          {g.is_system && <span className="text-[10px] text-slate-400">system</span>}
                        </div>
                        <div className="mt-0.5 line-clamp-2 text-[11px] text-slate-500">
                          {g.description || g.slug}
                        </div>
                        <div className="mt-1 text-[11px] text-slate-400">
                          {g.term_count} terms · {g.usage_count} linked assets
                        </div>
                      </div>
                    </button>
                  )
                })}
              </div>
            </CardContent>
          </Card>
        </div>

        {/* Right Pane: Terms in Selected Group */}
        <div className="lg:col-span-8">
          <Card>
            <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2 space-y-0 pb-3">
              <div className="min-w-0">
                <CardTitle className="flex flex-wrap items-center gap-2 text-base">
                  {selectedGroup ? (
                    <>
                      <span className={`inline-block h-2.5 w-2.5 rounded-full ${tagColorDotClass(selectedGroup.color_key)}`} />
                      {selectedGroup.name}
                    </>
                  ) : (
                    <>
                      <BookOpen className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                      All Glossary Terms
                    </>
                  )}
                </CardTitle>
                <div className="mt-1 text-xs text-slate-500">
                  {selectedGroup
                    ? selectedGroup.description || selectedGroup.slug
                    : 'Filter by keyword, domain, or approval status.'}
                </div>
              </div>
              {canManage && (
                <div className="flex flex-wrap gap-1.5">
                  {selectedGroup && (
                    <>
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
                    </>
                  )}
                  <Button size="sm" onClick={() => openCreateTerm('create_direct')}>
                    <Plus className="h-3.5 w-3.5" /> New Term
                  </Button>
                </div>
              )}
            </CardHeader>

            {/* Filter Row */}
            <div className="flex flex-col gap-2 border-y border-slate-100 bg-slate-50/50 px-4 py-3 sm:flex-row sm:items-center dark:border-slate-800 dark:bg-slate-900/40">
              <div className="relative flex-1">
                <Search className="absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
                <Input
                  value={qInput}
                  onChange={(e) => setQInput(e.target.value)}
                  placeholder="Search glossary terms…"
                  className="h-9 pl-8 text-xs"
                />
              </div>
              <SelectMenu
                value={domainFilter}
                onValueChange={setDomainFilter}
                ariaLabel="Filter domain"
                size="sm"
                className="w-full sm:w-[165px]"
                options={[
                  { value: '', label: 'All domains' },
                  ...readDomains.map((d) => ({ value: d.domain_slug, label: d.domain_name || d.domain_slug })),
                ]}
              />
              <SelectMenu
                value={statusFilter}
                onValueChange={setStatusFilter}
                ariaLabel="Filter status"
                size="sm"
                className="w-full sm:w-[155px]"
                options={[
                  { value: '', label: 'Any status' },
                  ...['approved', 'draft', 'pending_approval', 'deprecated'].map((s) => ({ value: s, label: s })),
                ]}
              />
              {(qInput || domainFilter || statusFilter) && (
                <button
                  type="button"
                  onClick={() => {
                    setQInput('')
                    setDomainFilter('')
                    setStatusFilter('')
                  }}
                  className="text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                >
                  Reset
                </button>
              )}
            </div>

            {termsQuery.isError && (
              <div className="flex items-center gap-2 p-4 text-sm text-red-600">
                <TriangleAlert className="h-4 w-4" />
                {termsQuery.error instanceof ApiError && termsQuery.error.status === 403
                  ? '403 Forbidden — no metadata:read access.'
                  : (termsQuery.error as Error).message}
              </div>
            )}

            <CardContent className="p-0">
              <div className="overflow-x-auto">
                <table className="w-full text-sm">
                  <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                    <tr>
                      <th className="px-4 py-2.5 font-medium">Term</th>
                      <th className="px-4 py-2.5 font-medium">Definition</th>
                      {!selectedGroup && <th className="px-4 py-2.5 font-medium">Group</th>}
                      <th className="px-4 py-2.5 font-medium">Domain</th>
                      <th className="px-4 py-2.5 font-medium">Status</th>
                      <th className="px-4 py-2.5 text-right font-medium">Links</th>
                      {canManage && <th className="px-4 py-2.5 text-right font-medium">Actions</th>}
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                    {termsQuery.isLoading &&
                      [0, 1, 2, 3].map((i) => (
                        <tr key={i} className="animate-pulse">
                          <td className="px-4 py-3"><div className="h-4 w-32 rounded bg-slate-200 dark:bg-slate-800" /></td>
                          <td className="px-4 py-3"><div className="h-3 w-52 rounded bg-slate-100 dark:bg-slate-800" /></td>
                          {!selectedGroup && <td className="px-4 py-3"><div className="h-5 w-20 rounded-full bg-slate-100 dark:bg-slate-800" /></td>}
                          <td className="px-4 py-3"><div className="h-5 w-16 rounded-full bg-slate-100 dark:bg-slate-800" /></td>
                          <td className="px-4 py-3"><div className="h-5 w-16 rounded-full bg-slate-100 dark:bg-slate-800" /></td>
                          <td className="px-4 py-3"><div className="ml-auto h-4 w-6 rounded bg-slate-100 dark:bg-slate-800" /></td>
                          {canManage && <td className="px-4 py-3" />}
                        </tr>
                      ))}
                    {!termsQuery.isLoading && terms.length === 0 && (
                      <tr>
                        <td
                          colSpan={(selectedGroup ? 5 : 6) + (canManage ? 1 : 0)}
                          className="px-4 py-12 text-center"
                        >
                          <div className="text-sm font-medium text-slate-600 dark:text-slate-300">
                            No glossary terms in {selectedGroup ? `“${selectedGroup.name}”` : 'this view'} yet
                          </div>
                          <div className="mt-1 text-xs text-slate-500">
                            {canManage
                              ? 'Click “New Term” to add one immediately, or “Propose Term” to route through approval.'
                              : 'Try adjusting your search or selecting another group.'}
                          </div>
                        </td>
                      </tr>
                    )}
                    {terms.map((t) => (
                      <tr key={t.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                        <td className="px-4 py-2.5">
                          <Link
                            to={`/glossary/${t.id}`}
                            className="font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                          >
                            {t.name}
                          </Link>
                          {t.slug && t.slug.toLowerCase() !== t.name.toLowerCase() && (
                            <div className="font-mono text-[11px] text-slate-400">{t.slug}</div>
                          )}
                        </td>
                        <td className="max-w-[260px] px-4 py-2.5 text-xs text-slate-600 dark:text-slate-300">
                          <div className="line-clamp-2">{t.definition}</div>
                        </td>
                        {!selectedGroup && (
                          <td className="px-4 py-2.5">
                            {t.group_name ? (
                              <Badge variant="palette" className={tagColorBadgeClass(t.group_color_key ?? 'blue')}>
                                {t.group_name}
                              </Badge>
                            ) : (
                              <span className="text-xs text-slate-400">—</span>
                            )}
                          </td>
                        )}
                        <td className="px-4 py-2.5">
                          <Badge variant="palette" className={domainBadgeClass(t.domain_slug)}>
                            {t.domain_name || t.domain_slug}
                          </Badge>
                        </td>
                        <td className="px-4 py-2.5">
                          <Badge variant="palette" className={glossaryStatusBadgeClass(t.status)}>
                            {t.status}
                          </Badge>
                        </td>
                        <td className="px-4 py-2.5 text-right text-xs tabular-nums text-slate-500">
                          {t.usage_count ?? 0}
                        </td>
                        {canManage && (
                          <td className="px-4 py-2.5">
                            <div className="flex justify-end gap-1">
                              <Button size="icon" variant="ghost" title="Edit term" onClick={() => openEditTerm(t)}>
                                <Pencil className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                size="icon"
                                variant="ghost"
                                title="Delete term"
                                onClick={() => setConfirmDeleteTerm(t)}
                              >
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
        </div>
      </div>

      {/* Group Create/Edit Modal */}
      <Modal
        title={groupModal === 'edit' ? 'Edit Glossary Group' : 'New Glossary Group'}
        open={groupModal !== null}
        onClose={() => setGroupModal(null)}
      >
        <div className="space-y-3">
          {groupModal === 'create' && (
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Slug</label>
              <Input
                value={groupForm.slug}
                onChange={(e) => setGroupForm({ ...groupForm, slug: e.target.value.toLowerCase() })}
                placeholder="e.g. finance-kpis"
              />
              <p className="mt-1 text-[11px] text-slate-400">
                Lowercase letters, digits, underscores or dashes. Auto-derived from name when empty.
              </p>
            </div>
          )}
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
            <Input
              value={groupForm.name}
              onChange={(e) => setGroupForm({ ...groupForm, name: e.target.value })}
              placeholder="e.g. Finance KPIs"
            />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Description</label>
            <Input
              value={groupForm.description}
              onChange={(e) => setGroupForm({ ...groupForm, description: e.target.value })}
              placeholder="What terms belong in this glossary group?"
            />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Color</label>
              <SelectMenu
                value={groupForm.color_key}
                onValueChange={(v) => setGroupForm({ ...groupForm, color_key: v })}
                ariaLabel="Group color"
                className="w-full"
                options={TAG_COLOR_KEYS.map((c) => ({
                  value: c,
                  label: c,
                  badge: <span className={`inline-block h-2.5 w-2.5 rounded-full ${tagColorDotClass(c)}`} />,
                }))}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Sort order</label>
              <Input
                type="number"
                value={groupForm.sort_order}
                onChange={(e) => setGroupForm({ ...groupForm, sort_order: Number(e.target.value) })}
              />
            </div>
          </div>
          {groupError && <p className="text-sm text-rose-600">{groupError}</p>}
          <div className="flex justify-end gap-2 pt-1">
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

      {/* Term Create / Edit / Propose Modal */}
      <Modal
        title={
          termModal === 'edit'
            ? `Edit Term — ${editingTerm?.name ?? ''}`
            : termModal === 'propose'
              ? 'Propose New Glossary Term'
              : `New Glossary Term${selectedGroup ? ` — ${selectedGroup.name}` : ''}`
        }
        open={termModal !== null}
        onClose={() => setTermModal(null)}
      >
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
            <Input
              value={termForm.name}
              onChange={(e) => setTermForm({ ...termForm, name: e.target.value })}
              placeholder="e.g. Net Revenue"
            />
          </div>
          {termModal !== 'edit' && (
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Slug</label>
              <Input
                value={termForm.slug}
                onChange={(e) => setTermForm({ ...termForm, slug: e.target.value.toLowerCase() })}
                placeholder="auto-generated from name"
              />
            </div>
          )}
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Definition *</label>
            <textarea
              value={termForm.definition}
              onChange={(e) => setTermForm({ ...termForm, definition: e.target.value })}
              rows={3}
              placeholder="Clear business definition and formula if applicable…"
              className="w-full rounded-md border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900"
            />
          </div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Glossary Group</label>
              <SelectMenu
                value={termForm.group_id}
                onValueChange={(v) => setTermForm({ ...termForm, group_id: v })}
                ariaLabel="Glossary Group"
                className="w-full"
                options={allGroups.map((g) => ({
                  value: g.id,
                  label: g.name,
                  badge: <span className={`inline-block h-2 w-2 rounded-full ${tagColorDotClass(g.color_key)}`} />,
                }))}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Domain *</label>
              <SelectMenu
                value={termForm.domain}
                onValueChange={(v) => setTermForm({ ...termForm, domain: v })}
                ariaLabel="Domain"
                className="w-full"
                options={(writableDomains.length ? writableDomains : readDomains).map((d) => ({
                  value: d.domain_slug,
                  label: d.domain_name || d.domain_slug,
                }))}
              />
            </div>
          </div>
          {termModal !== 'propose' && (
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Status</label>
              <SelectMenu
                value={termForm.status}
                onValueChange={(v) => setTermForm({ ...termForm, status: v })}
                ariaLabel="Status"
                className="w-full"
                options={[
                  { value: 'approved', label: 'approved' },
                  { value: 'draft', label: 'draft' },
                  { value: 'deprecated', label: 'deprecated' },
                ]}
              />
            </div>
          )}
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Synonyms (comma-separated)</label>
            <Input
              value={synonymsCsv}
              onChange={(e) => setSynonymsCsv(e.target.value)}
              placeholder="e.g. net sales, recognized revenue"
            />
          </div>
          {termModal === 'propose' && (
            <p className="text-xs text-slate-500">
              This will create a 2-step approval request (Data Steward → Data Owner) before the term becomes approved.
            </p>
          )}
          {termError && <p className="text-sm text-rose-600">{termError}</p>}
          <div className="flex justify-end gap-2 pt-1">
            <Button variant="outline" onClick={() => setTermModal(null)}>Cancel</Button>
            <Button disabled={createTerm.isPending || patchTerm.isPending} onClick={submitTerm}>
              {termModal === 'edit'
                ? 'Save'
                : termModal === 'propose'
                  ? 'Submit for Approval'
                  : 'Create Term'}
            </Button>
          </div>
        </div>
      </Modal>

      {/* Delete confirmation modal */}
      <Modal
        title="Delete Glossary Term"
        open={confirmDeleteTerm !== null}
        onClose={() => setConfirmDeleteTerm(null)}
      >
        <div className="space-y-3">
          <p className="text-sm text-slate-600 dark:text-slate-300">
            Delete glossary term <span className="font-semibold">{confirmDeleteTerm?.name}</span>? This will also remove any asset links pointing to this term.
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setConfirmDeleteTerm(null)}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={deleteTerm.isPending}
              onClick={() => confirmDeleteTerm && deleteTerm.mutate(confirmDeleteTerm.id)}
            >
              Delete
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
