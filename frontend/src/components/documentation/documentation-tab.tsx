import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  BookOpenText,
  FileText,
  FileType,
  Network,
  Pencil,
  Plus,
  Save,
  Trash2,
  UploadCloud,
  X,
} from 'lucide-react'
import { api, ApiError, type DocumentationItem } from '@/api/client'
import Modal from '@/components/modal'
import { SafeMarkdown } from '@/components/safe-markdown'
import { Badge, Button, Card, CardContent } from '@/components/ui'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'
import { useToast } from '@/hooks/use-toast'
import { cn, formatDateTime } from '@/lib/utils'
import { MarkdownEditor } from './markdown-editor'
import { PdfViewer } from './pdf-viewer'
import {
  DOC_TYPE_REGISTRY,
  docTypeMeta,
  formatFileSize,
  type DocType,
  type HackoladeERDModel,
} from './types'

const HackoladeErdViewer = lazy(() => import('./hackolade-erd-viewer'))

function DocTypeIcon({ type, className = 'h-4 w-4' }: { type: string; className?: string }) {
  if (type === 'pdf') return <FileType className={cn(className, 'text-rose-600')} />
  if (type === 'hackolade_erd') return <Network className={cn(className, 'text-indigo-600')} />
  return <FileText className={cn(className, 'text-emerald-600')} />
}

export interface DocumentationTabProps {
  targetType: 'asset' | 'data_product'
  targetId?: string
  targetSlug?: string
  domainId?: string | null
  knownAssets?: Array<{ name: string; fqn: string }>
}

export function DocumentationTab({
  targetType,
  targetId,
  targetSlug,
  domainId,
  knownAssets,
}: DocumentationTabProps) {
  const queryClient = useQueryClient()
  const toast = useToast()

  const writePerm = targetType === 'data_product' ? 'marketplace_docs:write' : 'asset_docs:write'
  const deletePerm = targetType === 'data_product' ? 'marketplace_docs:delete' : 'asset_docs:delete'
  const canWriteScoped = usePermission(writePerm, domainId ?? undefined)
  const canWriteAny = useHasPermissionAnywhere(writePerm)
  const canDeleteScoped = usePermission(deletePerm, domainId ?? undefined)
  const canDeleteAny = useHasPermissionAnywhere(deletePerm)

  const canWrite = targetType === 'data_product' && !domainId ? canWriteAny : canWriteScoped
  const canDelete = targetType === 'data_product' && !domainId ? canDeleteAny : canDeleteScoped

  const queryKey = useMemo(
    () => ['documentation', targetType, targetType === 'asset' ? targetId : targetSlug],
    [targetType, targetId, targetSlug],
  )

  const listQuery = useQuery({
    queryKey,
    queryFn: () =>
      targetType === 'asset'
        ? api.assetDocumentationList(targetId!)
        : api.marketplaceDocumentationList(targetSlug!),
    enabled: targetType === 'asset' ? Boolean(targetId) : Boolean(targetSlug),
    retry: false,
  })

  const items = useMemo(() => listQuery.data?.items ?? [], [listQuery.data])
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [addOpen, setAddOpen] = useState(false)
  const [addType, setAddType] = useState<DocType>('markdown')
  const [addTitle, setAddTitle] = useState('')
  const [addDesc, setAddDesc] = useState('')
  const [addMarkdown, setAddMarkdown] = useState('')
  const [addFile, setAddFile] = useState<File | null>(null)

  const [editing, setEditing] = useState(false)
  const [editTitle, setEditTitle] = useState('')
  const [editDesc, setEditDesc] = useState('')
  const [editMarkdown, setEditMarkdown] = useState('')
  const [replaceFile, setReplaceFile] = useState<File | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<DocumentationItem | null>(null)

  const selected = useMemo(
    () => items.find((i) => i.id === selectedId) ?? items[0] ?? null,
    [items, selectedId],
  )
  const activeDocId = selected?.id ?? null

  useEffect(() => {
    setEditing(false)
    setReplaceFile(null)
  }, [activeDocId])

  const resetAddForm = () => {
    setAddType('markdown')
    setAddTitle('')
    setAddDesc('')
    setAddMarkdown('')
    setAddFile(null)
  }

  const createMut = useMutation({
    mutationFn: async () => {
      if (addType === 'markdown') {
        const body = {
          doc_type: 'markdown' as const,
          title: addTitle.trim(),
          description: addDesc.trim(),
          content_text: addMarkdown,
        }
        return targetType === 'asset'
          ? api.assetDocumentationCreateJSON(targetId!, body)
          : api.marketplaceDocumentationCreateJSON(targetSlug!, body)
      }
      if (!addFile) {
        throw new Error('Please choose a file to upload.')
      }
      const form = new FormData()
      form.set('doc_type', addType)
      if (addTitle.trim()) form.set('title', addTitle.trim())
      if (addDesc.trim()) form.set('description', addDesc.trim())
      form.set('file', addFile)
      return targetType === 'asset'
        ? api.assetDocumentationCreateForm(targetId!, form)
        : api.marketplaceDocumentationCreateForm(targetSlug!, form)
    },
    onSuccess: (created) => {
      toast.success(`Added “${created.title}”`)
      setAddOpen(false)
      resetAddForm()
      setSelectedId(created.id)
      void queryClient.invalidateQueries({ queryKey })
    },
    onError: (err) => {
      toast.error(err instanceof ApiError ? err.message : String(err))
    },
  })

  const updateMut = useMutation({
    mutationFn: async () => {
      if (!selected) throw new Error('No document selected')
      if (replaceFile) {
        const form = new FormData()
        if (editTitle.trim()) form.set('title', editTitle.trim())
        form.set('description', editDesc.trim())
        form.set('file', replaceFile)
        return api.documentationPatchForm(selected.id, form)
      }
      return api.documentationPatchJSON(selected.id, {
        title: editTitle.trim(),
        description: editDesc.trim(),
        content_text: selected.doc_type === 'markdown' ? editMarkdown : undefined,
      })
    },
    onSuccess: (updated) => {
      toast.success(`Saved “${updated.title}”`)
      setEditing(false)
      setReplaceFile(null)
      void queryClient.invalidateQueries({ queryKey })
    },
    onError: (err) => {
      toast.error(err instanceof ApiError ? err.message : String(err))
    },
  })

  const deleteMut = useMutation({
    mutationFn: (id: string) => api.documentationDelete(id),
    onSuccess: () => {
      toast.success('Documentation deleted')
      setDeleteTarget(null)
      setSelectedId(null)
      void queryClient.invalidateQueries({ queryKey })
    },
    onError: (err) => {
      toast.error(err instanceof ApiError ? err.message : String(err))
    },
  })

  const beginEdit = (doc: DocumentationItem) => {
    setEditTitle(doc.title)
    setEditDesc(doc.description || '')
    setEditMarkdown(doc.content_text || '')
    setReplaceFile(null)
    setEditing(true)
  }

  const addTypeDef = docTypeMeta(addType)

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-xs text-slate-500">
          <BookOpenText className="h-4 w-4 text-emerald-600" />
          <span>
            {items.length} document{items.length === 1 ? '' : 's'} attached
          </span>
        </div>
        {canWrite && (
          <Button size="sm" onClick={() => { resetAddForm(); setAddOpen(true) }}>
            <Plus className="h-3.5 w-3.5" /> Add Document
          </Button>
        )}
      </div>

      {listQuery.isLoading ? (
        <Card>
          <CardContent className="p-6 text-sm text-slate-500">Loading documentation…</CardContent>
        </Card>
      ) : listQuery.isError ? (
        <Card>
          <CardContent className="p-6 text-sm text-rose-600">
            Failed to load documentation: {listQuery.error instanceof ApiError ? listQuery.error.message : String(listQuery.error)}
          </CardContent>
        </Card>
      ) : items.length === 0 ? (
        <Card>
          <CardContent className="flex flex-col items-center justify-center gap-3 py-12 text-center">
            <BookOpenText className="h-8 w-8 text-slate-300 dark:text-slate-600" />
            <div className="space-y-1">
              <div className="text-sm font-medium text-slate-700 dark:text-slate-200">
                No documentation yet
              </div>
              <p className="max-w-md text-xs text-slate-500">
                Attach Markdown notes, PDF specifications, or interactive Hackolade ER Diagrams (`.hck.json`) to help users understand this {targetType === 'data_product' ? 'Data Product' : 'Asset'}.
              </p>
            </div>
            {canWrite && (
              <Button size="sm" onClick={() => { resetAddForm(); setAddOpen(true) }}>
                <Plus className="h-3.5 w-3.5" /> Add First Document
              </Button>
            )}
          </CardContent>
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Document list */}
          <div className="space-y-2 lg:col-span-4 xl:col-span-3">
            {items.map((doc) => {
              const isSelected = selected?.id === doc.id
              const meta = docTypeMeta(doc.doc_type)
              return (
                <button
                  key={doc.id}
                  type="button"
                  onClick={() => setSelectedId(doc.id)}
                  className={cn(
                    'flex w-full items-start gap-2.5 rounded-lg border p-3 text-left transition-colors',
                    isSelected
                      ? 'border-emerald-500/70 bg-emerald-50/40 shadow-sm dark:border-emerald-600/60 dark:bg-emerald-950/20'
                      : 'border-slate-200 bg-white hover:border-slate-300 hover:bg-slate-50/70 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-slate-700',
                  )}
                >
                  <DocTypeIcon type={doc.doc_type} className="mt-0.5 h-4 w-4 shrink-0" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-medium text-slate-900 dark:text-slate-100">
                      {doc.title}
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-1.5">
                      <Badge variant="secondary" className="!px-1.5 !py-0 !text-[10px]">
                        {meta.shortLabel}
                      </Badge>
                      {doc.file_size_bytes ? (
                        <span className="text-[10px] text-slate-400">
                          {formatFileSize(doc.file_size_bytes)}
                        </span>
                      ) : null}
                    </div>
                  </div>
                </button>
              )
            })}
          </div>

          {/* Selected document viewer / editor */}
          {selected && (
            <div className="lg:col-span-8 xl:col-span-9">
              <Card>
                <CardContent className="space-y-4 p-5">
                  <div className="flex flex-wrap items-start justify-between gap-3 border-b border-slate-100 pb-4 dark:border-slate-800">
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <DocTypeIcon type={selected.doc_type} className="h-5 w-5" />
                        <h3 className="text-lg font-semibold text-slate-900 dark:text-slate-100">
                          {selected.title}
                        </h3>
                        <Badge variant="secondary">{docTypeMeta(selected.doc_type).shortLabel}</Badge>
                      </div>
                      {selected.description && !editing && (
                        <p className="text-xs text-slate-500 dark:text-slate-400">
                          {selected.description}
                        </p>
                      )}
                      <div className="text-[11px] text-slate-400">
                        Updated {formatDateTime(selected.updated_at)}
                        {selected.updated_by_name ? ` by ${selected.updated_by_name}` : ''}
                      </div>
                    </div>

                    <div className="flex items-center gap-1.5">
                      {canWrite && !editing && (
                        <Button size="sm" variant="outline" onClick={() => beginEdit(selected)}>
                          <Pencil className="h-3.5 w-3.5" /> Edit
                        </Button>
                      )}
                      {canDelete && !editing && (
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:hover:bg-rose-950/30"
                          onClick={() => setDeleteTarget(selected)}
                          aria-label={`Delete ${selected.title}`}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      )}
                    </div>
                  </div>

                  {editing ? (
                    <div className="space-y-3">
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <label className="space-y-1 text-xs">
                          <span className="font-medium text-slate-600 dark:text-slate-300">Title</span>
                          <input
                            type="text"
                            value={editTitle}
                            onChange={(e) => setEditTitle(e.target.value)}
                            className="h-9 w-full rounded-md border border-slate-200 bg-white px-3 text-sm dark:border-slate-700 dark:bg-slate-950"
                          />
                        </label>
                        <label className="space-y-1 text-xs">
                          <span className="font-medium text-slate-600 dark:text-slate-300">Short description</span>
                          <input
                            type="text"
                            value={editDesc}
                            onChange={(e) => setEditDesc(e.target.value)}
                            placeholder="Optional summary"
                            className="h-9 w-full rounded-md border border-slate-200 bg-white px-3 text-sm dark:border-slate-700 dark:bg-slate-950"
                          />
                        </label>
                      </div>

                      {selected.doc_type === 'markdown' ? (
                        <MarkdownEditor value={editMarkdown} onChange={setEditMarkdown} />
                      ) : (
                        <div className="space-y-1.5 rounded-lg border border-dashed border-slate-300 bg-slate-50/70 p-4 text-xs dark:border-slate-700 dark:bg-slate-900/40">
                          <div className="font-medium text-slate-700 dark:text-slate-200">
                            Replace {docTypeMeta(selected.doc_type).shortLabel} file (optional)
                          </div>
                          <input
                            type="file"
                            accept={docTypeMeta(selected.doc_type).accept}
                            onChange={(e) => setReplaceFile(e.target.files?.[0] ?? null)}
                            className="block w-full text-xs text-slate-600 file:mr-3 file:rounded-md file:border-0 file:bg-emerald-50 file:px-3 file:py-1.5 file:text-xs file:font-medium file:text-emerald-700 hover:file:bg-emerald-100 dark:text-slate-300"
                          />
                        </div>
                      )}

                      <div className="flex justify-end gap-2 pt-1">
                        <Button size="sm" variant="ghost" onClick={() => setEditing(false)}>
                          <X className="h-3.5 w-3.5" /> Cancel
                        </Button>
                        <Button
                          size="sm"
                          disabled={updateMut.isPending || !editTitle.trim()}
                          onClick={() => updateMut.mutate()}
                        >
                          <Save className="h-3.5 w-3.5" /> {updateMut.isPending ? 'Saving…' : 'Save Changes'}
                        </Button>
                      </div>
                    </div>
                  ) : selected.doc_type === 'markdown' ? (
                    selected.content_text?.trim() ? (
                      <SafeMarkdown content={selected.content_text} />
                    ) : (
                      <p className="text-sm italic text-slate-400">Empty Markdown document.</p>
                    )
                  ) : selected.doc_type === 'pdf' && selected.file_url ? (
                    <PdfViewer
                      title={selected.title}
                      fileUrl={selected.file_url}
                      fileName={selected.file_name}
                      fileSizeBytes={selected.file_size_bytes}
                    />
                  ) : selected.doc_type === 'hackolade_erd' && selected.content_json ? (
                    <Suspense
                      fallback={
                        <div className="flex h-64 items-center justify-center text-sm text-slate-500">
                          Loading ER Diagram…
                        </div>
                      }
                    >
                      <HackoladeErdViewer
                        model={selected.content_json as unknown as HackoladeERDModel}
                        knownAssets={knownAssets}
                      />
                    </Suspense>
                  ) : (
                    <p className="text-sm text-slate-500">Unsupported or empty document payload.</p>
                  )}
                </CardContent>
              </Card>
            </div>
          )}
        </div>
      )}

      {/* Add Document Modal */}
      <Modal
        title="Add Documentation"
        open={addOpen}
        onClose={() => setAddOpen(false)}
        maxWidthClass="max-w-3xl"
      >
        <div className="space-y-4">
          {/* Extensible doc_type selector */}
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            {DOC_TYPE_REGISTRY.map((dt) => {
              const active = addType === dt.type
              return (
                <button
                  key={dt.type}
                  type="button"
                  onClick={() => {
                    setAddType(dt.type)
                    setAddFile(null)
                  }}
                  className={cn(
                    'flex flex-col items-start gap-1 rounded-lg border p-3 text-left transition-colors',
                    active
                      ? 'border-emerald-500 bg-emerald-50/50 ring-1 ring-emerald-500/40 dark:border-emerald-500 dark:bg-emerald-950/30'
                      : 'border-slate-200 bg-white hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900',
                  )}
                >
                  <div className="flex items-center gap-1.5 text-xs font-semibold text-slate-900 dark:text-slate-100">
                    <DocTypeIcon type={dt.type} className="h-4 w-4" />
                    {dt.shortLabel}
                  </div>
                  <p className="text-[11px] leading-snug text-slate-500 dark:text-slate-400">
                    {dt.description}
                  </p>
                </button>
              )
            })}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="space-y-1 text-xs">
              <span className="font-medium text-slate-700 dark:text-slate-300">
                Title {addType === 'markdown' ? '*' : '(optional — defaults to file/model name)'}
              </span>
              <input
                type="text"
                value={addTitle}
                onChange={(e) => setAddTitle(e.target.value)}
                placeholder={addType === 'hackolade_erd' ? 'e.g. Equipment & Fleet ER Diagram' : 'Document title'}
                className="h-9 w-full rounded-md border border-slate-200 bg-white px-3 text-sm dark:border-slate-700 dark:bg-slate-950"
              />
            </label>
            <label className="space-y-1 text-xs">
              <span className="font-medium text-slate-700 dark:text-slate-300">Short description</span>
              <input
                type="text"
                value={addDesc}
                onChange={(e) => setAddDesc(e.target.value)}
                placeholder="Optional summary"
                className="h-9 w-full rounded-md border border-slate-200 bg-white px-3 text-sm dark:border-slate-700 dark:bg-slate-950"
              />
            </label>
          </div>

          {addType === 'markdown' ? (
            <MarkdownEditor
              value={addMarkdown}
              onChange={setAddMarkdown}
              minHeightClass="min-h-[260px]"
            />
          ) : (
            <label className="flex cursor-pointer flex-col items-center justify-center gap-2 rounded-lg border-2 border-dashed border-slate-300 bg-slate-50/70 p-6 text-center transition-colors hover:border-emerald-400 hover:bg-emerald-50/20 dark:border-slate-700 dark:bg-slate-900/40">
              <UploadCloud className="h-7 w-7 text-slate-400" />
              <div className="text-xs font-medium text-slate-700 dark:text-slate-200">
                {addFile ? `${addFile.name} (${formatFileSize(addFile.size)})` : `Choose a ${addTypeDef.label} file`}
              </div>
              <div className="text-[11px] text-slate-400">
                Accepted: {addTypeDef.accept} · {addTypeDef.maxSizeLabel}
              </div>
              <input
                type="file"
                accept={addTypeDef.accept}
                onChange={(e) => setAddFile(e.target.files?.[0] ?? null)}
                className="hidden"
              />
            </label>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setAddOpen(false)}>Cancel</Button>
            <Button
              disabled={
                createMut.isPending ||
                (addType === 'markdown' ? !addTitle.trim() : !addFile)
              }
              onClick={() => createMut.mutate()}
            >
              {createMut.isPending ? 'Saving…' : addType === 'markdown' ? 'Create Document' : 'Upload & Attach'}
            </Button>
          </div>
        </div>
      </Modal>

      {/* Delete Confirmation Modal */}
      <Modal
        title={`Delete Document — ${deleteTarget?.title ?? ''}`}
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
      >
        <div className="space-y-3 text-sm">
          <p>
            Are you sure you want to delete <span className="font-medium">{deleteTarget?.title}</span>?
          </p>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={deleteMut.isPending || !deleteTarget}
              onClick={() => deleteTarget && deleteMut.mutate(deleteTarget.id)}
            >
              {deleteMut.isPending ? 'Deleting…' : 'Delete'}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
