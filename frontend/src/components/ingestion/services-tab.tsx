import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { CalendarClock, Pencil, Play, Plug, Trash2, TriangleAlert, UploadCloud } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { Service } from '@/api/client'
import { Badge, Button, Card, CardContent, Input } from '@/components/ui'
import Modal from '@/components/modal'
import { PlatformIcon } from '@/components/platform-icon'
import { relativeFutureTime } from '@/components/ingestion/schedule-helpers'
import { useToast } from '@/hooks/use-toast'
import { statusBadgeClass } from '@/lib/badges'
import { formatDateTime, relativeTime } from '@/lib/utils'

function StatusBadge({ status }: { status: string }) {
  return <Badge variant="palette" className={statusBadgeClass(status)}>{status}</Badge>
}

export function ServicesTab({
  services,
  isLoading,
  canRun,
  onEdit,
  onChanged,
  onUpload,
  onShowRuns,
  onManageSchedule,
}: {
  services: Service[]
  isLoading: boolean
  canRun: boolean
  onEdit: (s: Service) => void
  onChanged: () => void
  onUpload: (s: Service) => void
  onShowRuns: () => void
  onManageSchedule: (s: Service) => void
}) {
  const toast = useToast()
  const queryClient = useQueryClient()
  const [testingId, setTestingId] = useState<string | null>(null)
  const [runningId, setRunningId] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Service | null>(null)
  const [deleteAssets, setDeleteAssets] = useState(false)
  const [deleteConfirmText, setDeleteConfirmText] = useState('')

  const closeDeleteModal = () => {
    setDeleteTarget(null)
    setDeleteAssets(false)
    setDeleteConfirmText('')
  }

  const openDeleteModal = (s: Service) => {
    setDeleteTarget(s)
    setDeleteAssets(false)
    setDeleteConfirmText('')
  }

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
    void queryClient.invalidateQueries({ queryKey: ['catalog-assets'] })
    void queryClient.invalidateQueries({ queryKey: ['catalog-facets'] })
    void queryClient.invalidateQueries({ queryKey: ['catalog-summary'] })
    void queryClient.invalidateQueries({ queryKey: ['marketplace-products'] })
    onChanged()
  }

  const testMutation = useMutation({
    mutationFn: (id: string) => api.serviceTest(id),
    onMutate: (id) => setTestingId(id),
    onSuccess: (res) => {
      if (res.ok) toast.success(res.message)
      else toast.error(res.message)
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => { setTestingId(null); invalidate() },
  })

  const runMutation = useMutation({
    mutationFn: (id: string) => api.serviceRun(id),
    onMutate: (id) => setRunningId(id),
    onSuccess: (res) => {
      toast.success(`Ingestion run queued — ${res.run_id.slice(0, 12)}…`)
      invalidate()
      onShowRuns()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => setRunningId(null),
  })

  const deleteMutation = useMutation({
    mutationFn: ({ id, withAssets }: { id: string; withAssets: boolean }) =>
      api.serviceDelete(id, { delete_assets: withAssets }),
    onSuccess: (res) => {
      toast.success(res.message || 'Service deleted')
      closeDeleteModal()
      invalidate()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  return (
    <>
      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Service</th>
                  <th className="px-4 py-2.5 font-medium">Platform</th>
                  <th className="px-4 py-2.5 font-medium">Target</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 font-medium">Schedule</th>
                  <th className="px-4 py-2.5 text-right font-medium">Assets</th>
                  <th className="px-4 py-2.5 font-medium">Last Test</th>
                  <th className="px-4 py-2.5 font-medium">Last Run</th>
                  <th className="px-4 py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody>
                {isLoading && <tr><td colSpan={9} className="px-4 py-8 text-center text-slate-500">Loading services…</td></tr>}
                {!isLoading && services.length === 0 && (
                  <tr>
                    <td colSpan={9} className="px-4 py-12 text-center">
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No services yet</div>
                      <div className="mt-1 text-xs text-slate-500">Click “+ Add Service” to register a Snowflake, Power BI, or dbt connector.</div>
                    </td>
                  </tr>
                )}
                {services.map((s) => (
                  <tr key={s.id} className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
                    <td className="px-4 py-3">
                      <div className="min-w-0">
                        <div className="truncate font-medium">{s.display_name}</div>
                        <div className="truncate font-mono text-[11px] text-slate-500">{s.name}</div>
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <span className="inline-flex items-center gap-1.5 text-xs font-medium capitalize">
                        <PlatformIcon platform={s.platform} className="h-4 w-4" /> {s.platform}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-xs text-slate-500">
                      {s.target_service_name ? (
                        <span className="inline-flex items-center gap-1 font-mono">
                          → <PlatformIcon platform={services.find((x) => x.id === s.target_service_id)?.platform ?? 'snowflake'} className="h-3.5 w-3.5" />
                          {s.target_service_name}
                        </span>
                      ) : '—'}
                    </td>
                    <td className="px-4 py-3">
                      <Badge variant="palette" className={s.is_enabled ? statusBadgeClass('enabled') : statusBadgeClass('disabled')}>
                        {s.is_enabled ? 'enabled' : 'disabled'}
                      </Badge>
                    </td>
                    <td className="px-4 py-3">
                      {s.platform === 'snowflake' || s.platform === 'powerbi' ? (
                        (s.active_schedule_count ?? 0) > 0 ? (
                          <button
                            type="button"
                            onClick={() => onManageSchedule(s)}
                            className="flex flex-col items-start gap-0.5 text-left transition-colors hover:text-emerald-700 dark:hover:text-emerald-400"
                            title={s.next_scheduled_run_at ? `Next run: ${formatDateTime(s.next_scheduled_run_at)}` : 'View schedules'}
                          >
                            <span className="inline-flex items-center gap-1 text-xs font-medium text-emerald-700 dark:text-emerald-400">
                              <CalendarClock className="h-3.5 w-3.5" />
                              {s.active_schedule_count} active
                            </span>
                            {s.next_scheduled_run_at && (
                              <span className="text-[10px] text-slate-400">
                                {relativeFutureTime(s.next_scheduled_run_at)}
                              </span>
                            )}
                          </button>
                        ) : (
                          <button
                            type="button"
                            onClick={() => onManageSchedule(s)}
                            className="inline-flex items-center gap-1 text-xs text-slate-400 transition-colors hover:text-emerald-700 dark:hover:text-emerald-400"
                          >
                            <CalendarClock className="h-3.5 w-3.5" />
                            <span>Manual</span>
                          </button>
                        )
                      ) : (
                        <span className="text-xs text-slate-400">—</span>
                      )}
                    </td>
                    <td className="px-4 py-3 text-right tabular-nums">{s.asset_count}</td>
                    <td className="px-4 py-3">
                      {s.last_test_status ? (
                        <div title={s.last_test_message ?? ''} className="flex w-fit flex-col items-start gap-0.5">
                          <Badge variant="palette" className={s.last_test_status === 'ok' ? statusBadgeClass('success') : statusBadgeClass('fail')}>
                            {s.last_test_status}
                          </Badge>
                          <span className="text-[10px] text-slate-400" title={s.last_tested_at ? formatDateTime(s.last_tested_at) : ''}>
                            {s.last_tested_at ? relativeTime(s.last_tested_at) : ''}
                          </span>
                        </div>
                      ) : <span className="text-xs text-slate-400">—</span>}
                    </td>
                    <td className="px-4 py-3">
                      {s.last_run_status ? (
                        <div className="flex w-fit flex-col items-start gap-0.5">
                          <StatusBadge status={s.last_run_status} />
                          <span className="text-[10px] text-slate-400" title={s.last_run_at ? formatDateTime(s.last_run_at) : ''}>
                            {s.last_run_at ? relativeTime(s.last_run_at) : ''}
                          </span>
                        </div>
                      ) : <span className="text-xs text-slate-400">—</span>}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap items-center justify-end gap-1">
                        {(s.platform === 'snowflake' || s.platform === 'powerbi') && canRun && (
                          <>
                            <Button size="sm" variant="outline" disabled={testingId === s.id} onClick={() => testMutation.mutate(s.id)}>
                              <Plug className="h-3.5 w-3.5" /> {testingId === s.id ? 'Testing…' : 'Test Connection'}
                            </Button>
                            <Button size="sm" disabled={runningId === s.id || !s.is_enabled} onClick={() => runMutation.mutate(s.id)}>
                              <Play className="h-3.5 w-3.5" /> {runningId === s.id ? 'Running…' : 'Run Now'}
                            </Button>
                          </>
                        )}
                        {s.platform === 'dbt' && (
                          <Button size="sm" variant="outline" onClick={() => onUpload(s)}>
                            <UploadCloud className="h-3.5 w-3.5" /> Upload Artifacts
                          </Button>
                        )}
                        {canRun && (
                          <>
                            <Button size="sm" variant="ghost" onClick={() => onEdit(s)} aria-label={`Edit ${s.name}`}>
                              <Pencil className="h-3.5 w-3.5" />
                            </Button>
                            <Button size="sm" variant="ghost" className="text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:hover:bg-rose-950/30" onClick={() => openDeleteModal(s)} aria-label={`Delete ${s.name}`}>
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
      <Modal
        title={`Delete Service — ${deleteTarget?.display_name ?? ''}`}
        open={Boolean(deleteTarget)}
        onClose={closeDeleteModal}
      >
        <div className="space-y-3.5 text-sm">
          <p>
            Are you sure you want to delete{' '}
            <span className="font-semibold">{deleteTarget?.display_name}</span>{' '}
            (<span className="font-mono text-xs text-slate-500">{deleteTarget?.name}</span>)?
          </p>

          <label className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-700 dark:bg-slate-800/40">
            <input
              type="checkbox"
              checked={deleteAssets}
              onChange={(e) => {
                setDeleteAssets(e.target.checked)
                if (!e.target.checked) setDeleteConfirmText('')
              }}
              className="mt-0.5 h-4 w-4 rounded border-slate-300 text-rose-600 focus:ring-rose-500"
            />
            <div className="min-w-0">
              <div className="text-xs font-semibold text-slate-800 dark:text-slate-100">
                Also permanently delete all catalog assets belonging to this service
                {typeof deleteTarget?.asset_count === 'number' && (
                  <span className="ml-1.5 rounded-full bg-rose-100 px-1.5 py-0.5 text-[10px] font-semibold text-rose-700 tabular-nums dark:bg-rose-950/70 dark:text-rose-300">
                    {deleteTarget.asset_count} assets
                  </span>
                )}
              </div>
              <div className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                Unchecked: catalog assets stay in Explore with <code className="font-mono">service_id = NULL</code>.
              </div>
            </div>
          </label>

          {deleteAssets ? (
            <div className="space-y-2.5 rounded-lg border border-rose-200 bg-rose-50/70 p-3 text-xs text-rose-800 dark:border-rose-900/70 dark:bg-rose-950/30 dark:text-rose-200">
              <div className="flex items-start gap-2">
                <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />
                <div>
                  <div className="font-semibold">This action cannot be undone.</div>
                  <p className="mt-0.5 text-[11px] opacity-90">
                    All catalog assets, columns, lineage edges, tag assignments, classifications, quality assertions,
                    sample data, documentation, and marketplace data products owned by{' '}
                    <span className="font-mono font-semibold">{deleteTarget?.name}</span> will be permanently deleted.
                  </p>
                </div>
              </div>
              <div>
                <label className="mb-1 block text-[11px] font-medium">
                  Type <span className="font-mono font-semibold">{deleteTarget?.name}</span> to confirm:
                </label>
                <Input
                  value={deleteConfirmText}
                  onChange={(e) => setDeleteConfirmText(e.target.value)}
                  placeholder={deleteTarget?.name ?? ''}
                  className="h-8 bg-white font-mono text-xs dark:bg-slate-900"
                />
              </div>
            </div>
          ) : (
            <p className="text-xs text-slate-500">
              Catalog assets ingested by this service will remain in the catalog, while its recurring ingestion
              schedules will be removed. Services referenced as a target by another service cannot be deleted.
            </p>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <Button variant="ghost" onClick={closeDeleteModal}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={
                deleteMutation.isPending ||
                !deleteTarget ||
                (deleteAssets && deleteConfirmText.trim() !== deleteTarget.name)
              }
              onClick={() =>
                deleteTarget &&
                deleteMutation.mutate({ id: deleteTarget.id, withAssets: deleteAssets })
              }
            >
              {deleteMutation.isPending
                ? 'Deleting…'
                : deleteAssets
                  ? 'Delete Service & Assets'
                  : 'Delete Service'}
            </Button>
          </div>
        </div>
      </Modal>
    </>
  )
}
