import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Copy, Pencil, Plus, Trash2 } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { AssetSampleQuery } from '@/api/client'
import { Badge, Button, Input } from '@/components/ui'
import { useToast } from '@/hooks/use-toast'
import { relativeTime } from '@/lib/utils'

function sourceBadge(src: string) {
  if (src === 'manual') return { label: 'Curated', cls: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300' }
  if (src === 'query_history') return { label: 'Popular', cls: 'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300' }
  return { label: 'Starter', cls: 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300' }
}

export function SampleQueriesPanel({
  assetId,
  queries,
  isLoading,
  canWrite,
  onCopy,
  onChanged,
}: {
  assetId: string
  queries: AssetSampleQuery[]
  isLoading: boolean
  canWrite: boolean
  onCopy: (text: string) => void
  onChanged: () => void
}) {
  const toast = useToast()
  const [adding, setAdding] = useState(false)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [sqlText, setSqlText] = useState('')
  const [isPublic, setIsPublic] = useState(false)

  const resetForm = () => {
    setAdding(false)
    setEditingId(null)
    setTitle('')
    setDescription('')
    setSqlText('')
    setIsPublic(false)
  }

  const createMut = useMutation({
    mutationFn: () => api.createSampleQuery(assetId, { title: title.trim(), description: description.trim(), sql_text: sqlText.trim(), is_public: isPublic }),
    onSuccess: () => {
      toast.success('Sample query added')
      resetForm()
      onChanged()
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const updateMut = useMutation({
    mutationFn: (qid: string) =>
      api.updateSampleQuery(assetId, qid, { title: title.trim(), description: description.trim(), sql_text: sqlText.trim(), is_public: isPublic }),
    onSuccess: () => {
      toast.success('Sample query updated')
      resetForm()
      onChanged()
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  const deleteMut = useMutation({
    mutationFn: (qid: string) => api.deleteSampleQuery(assetId, qid),
    onSuccess: () => {
      toast.success('Sample query deleted')
      onChanged()
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : String(err)),
  })

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-slate-500">
          Curated, popular Snowflake SELECT queries, and starter templates for this asset.
        </p>
        {canWrite && !adding && !editingId && (
          <Button size="sm" onClick={() => { resetForm(); setAdding(true) }}>
            <Plus className="h-3.5 w-3.5" /> Add Query
          </Button>
        )}
      </div>

      {(adding || editingId) && (
        <div className="space-y-3 rounded-lg border border-emerald-200 bg-emerald-50/30 p-4 dark:border-emerald-800 dark:bg-emerald-950/20">
          <div className="text-xs font-semibold text-slate-700 dark:text-slate-200">
            {editingId ? 'Edit Sample Query' : 'New Curated Sample Query'}
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <Input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Query title" className="h-9 text-xs" />
            <Input value={description} onChange={(e) => setDescription(e.target.value)} placeholder="Optional description" className="h-9 text-xs" />
          </div>
          <textarea
            value={sqlText}
            onChange={(e) => setSqlText(e.target.value)}
            rows={5}
            placeholder="SELECT ... FROM ... LIMIT 100;"
            className="w-full rounded-md border border-slate-200 bg-white p-2.5 font-mono text-xs focus:border-emerald-400 focus:outline-none dark:border-slate-700 dark:bg-slate-950"
          />
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-slate-600 dark:text-slate-300">
              <input type="checkbox" checked={isPublic} onChange={(e) => setIsPublic(e.target.checked)} />
              Show in Marketplace (public)
            </label>
            <div className="flex gap-2">
              <Button size="sm" variant="outline" onClick={resetForm}>Cancel</Button>
              <Button
                size="sm"
                disabled={!title.trim() || !sqlText.trim() || createMut.isPending || updateMut.isPending}
                onClick={() => (editingId ? updateMut.mutate(editingId) : createMut.mutate())}
              >
                {editingId ? 'Save Changes' : 'Create Query'}
              </Button>
            </div>
          </div>
        </div>
      )}

      {isLoading ? (
        <div className="py-6 text-center text-xs text-slate-500">Loading sample queries…</div>
      ) : queries.length === 0 ? (
        <div className="rounded-lg border border-dashed border-slate-300 p-8 text-center text-xs text-slate-500 dark:border-slate-700">
          No sample queries recorded yet.
        </div>
      ) : (
        <div className="space-y-3">
          {queries.map((q) => {
            const badge = sourceBadge(q.source)
            return (
              <div key={q.id} className="rounded-lg border border-slate-200 p-3.5 dark:border-slate-800">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-sm font-semibold text-slate-800 dark:text-slate-100">{q.title}</span>
                      <Badge variant="palette" className={badge.cls}>{badge.label}</Badge>
                      {q.is_public && (
                        <Badge variant="palette" className="border-teal-200 bg-teal-50 text-teal-700 dark:border-teal-800 dark:bg-teal-950/40 dark:text-teal-300">
                          Public
                        </Badge>
                      )}
                    </div>
                    {q.description && <p className="mt-0.5 text-xs text-slate-500">{q.description}</p>}
                    <div className="mt-1 flex flex-wrap items-center gap-3 text-[11px] text-slate-400">
                      {q.execution_count > 0 && <span>{q.execution_count.toLocaleString()} executions</span>}
                      {q.avg_duration_ms != null && <span>avg {q.avg_duration_ms} ms</span>}
                      {q.last_executed_at && <span>last run {relativeTime(q.last_executed_at)}</span>}
                    </div>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button size="sm" variant="outline" onClick={() => onCopy(q.sql_text)}>
                      <Copy className="h-3 w-3" /> Copy
                    </Button>
                    {canWrite && (
                      <>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label="Edit query"
                          onClick={() => {
                            setAdding(false)
                            setEditingId(q.id)
                            setTitle(q.title)
                            setDescription(q.description)
                            setSqlText(q.sql_text)
                            setIsPublic(q.is_public)
                          }}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label="Delete query"
                          onClick={() => deleteMut.mutate(q.id)}
                        >
                          <Trash2 className="h-3.5 w-3.5 text-rose-500" />
                        </Button>
                      </>
                    )}
                  </div>
                </div>
                <pre className="mt-2.5 max-h-56 overflow-auto rounded-md border border-slate-200 bg-slate-50 p-3 font-mono text-xs leading-relaxed text-slate-700 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-300">
                  {q.sql_text}
                </pre>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
