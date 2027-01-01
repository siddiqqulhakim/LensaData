import { useMemo, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  CalendarClock,
  Pause,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Trash2,
  Zap,
} from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { IngestionSchedule, Service } from '@/api/client'
import Modal from '@/components/modal'
import { PlatformIcon } from '@/components/platform-icon'
import { Badge, Button, Card, CardContent, CardTitle } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { describeCron, relativeFutureTime } from '@/components/ingestion/schedule-helpers'
import { useToast } from '@/hooks/use-toast'
import { statusBadgeClass } from '@/lib/badges'
import { formatDateTime, relativeTime } from '@/lib/utils'

export function SchedulesTab({
  schedules,
  services,
  isLoading,
  canManage,
  canRun,
  initialServiceFilter,
  onAdd,
  onEdit,
  onChanged,
  onShowRuns,
}: {
  schedules: IngestionSchedule[]
  services: Service[]
  isLoading: boolean
  canManage: boolean
  canRun: boolean
  initialServiceFilter?: string
  onAdd: (serviceId?: string) => void
  onEdit: (s: IngestionSchedule) => void
  onChanged: () => void
  onShowRuns: () => void
}) {
  const toast = useToast()
  const queryClient = useQueryClient()
  const [serviceFilter, setServiceFilter] = useState(initialServiceFilter ?? '')
  const [statusFilter, setStatusFilter] = useState('')
  const [togglingId, setTogglingId] = useState<string | null>(null)
  const [triggeringId, setTriggeringId] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<IngestionSchedule | null>(null)

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['ingestion-schedules'] })
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
    onChanged()
  }

  const toggleMutation = useMutation({
    mutationFn: (s: IngestionSchedule) => api.ingestionSchedulePatch(s.id, { is_enabled: !s.is_enabled }),
    onMutate: (s) => setTogglingId(s.id),
    onSuccess: (updated) => {
      toast.success(updated.is_enabled ? `Schedule "${updated.name}" enabled` : `Schedule "${updated.name}" paused`)
      invalidate()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => setTogglingId(null),
  })

  const triggerMutation = useMutation({
    mutationFn: (s: IngestionSchedule) => api.ingestionScheduleTrigger(s.id),
    onMutate: (s) => setTriggeringId(s.id),
    onSuccess: (res, s) => {
      toast.success(`Triggered "${s.name}" — ${res.run_id.slice(0, 12)}…`)
      invalidate()
      onShowRuns()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
    onSettled: () => setTriggeringId(null),
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.ingestionScheduleDelete(id),
    onSuccess: () => {
      toast.success('Schedule deleted')
      setDeleteTarget(null)
      invalidate()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const schedulableServices = useMemo(
    () => services.filter((s) => s.platform === 'snowflake' || s.platform === 'powerbi'),
    [services],
  )
  const serviceOptions = useMemo(
    () => [
      { value: '', label: 'All services' },
      ...schedulableServices.map((s) => ({ value: s.id, label: s.display_name, description: s.name })),
    ],
    [schedulableServices],
  )

  const filtered = useMemo(() => {
    return schedules.filter((s) => {
      if (serviceFilter && s.service_id !== serviceFilter) return false
      if (statusFilter === 'enabled' && !s.is_enabled) return false
      if (statusFilter === 'paused' && s.is_enabled) return false
      return true
    })
  }, [schedules, serviceFilter, statusFilter])

  return (
    <>
      <Card>
        <div className="flex flex-row flex-wrap items-center justify-between gap-3 px-6 pb-3 pt-6">
          <div className="flex items-baseline gap-2">
            <CardTitle className="text-base">Ingestion Schedules</CardTitle>
            <span className="text-xs text-slate-500">
              {filtered.length} schedule{filtered.length === 1 ? '' : 's'}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="w-44">
              <SelectMenu
                value={serviceFilter}
                onValueChange={setServiceFilter}
                options={serviceOptions}
                placeholder="All services"
                ariaLabel="Filter schedules by service"
                className="h-9"
              />
            </div>
            <div className="w-36">
              <SelectMenu
                value={statusFilter}
                onValueChange={setStatusFilter}
                ariaLabel="Filter schedules by status"
                className="h-9"
                options={[
                  { value: '', label: 'All statuses' },
                  { value: 'enabled', label: 'Enabled' },
                  { value: 'paused', label: 'Paused' },
                ]}
              />
            </div>
            <Button size="sm" variant="outline" onClick={invalidate} className="h-9">
              <RefreshCw className="h-3.5 w-3.5" /> Refresh
            </Button>
          </div>
        </div>

        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Schedule</th>
                  <th className="px-4 py-2.5 font-medium">Service</th>
                  <th className="px-4 py-2.5 font-medium">Cadence</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 font-medium">Next Run</th>
                  <th className="px-4 py-2.5 font-medium">Last Run</th>
                  <th className="px-4 py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody>
                {isLoading && (
                  <tr>
                    <td colSpan={7} className="px-4 py-8 text-center text-slate-500">
                      Loading schedules…
                    </td>
                  </tr>
                )}
                {!isLoading && filtered.length === 0 && (
                  <tr>
                    <td colSpan={7} className="px-4 py-12 text-center">
                      <CalendarClock className="mx-auto mb-2 h-7 w-7 text-slate-300 dark:text-slate-600" />
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">
                        {schedules.length === 0 ? 'No schedules configured yet' : 'No schedules match your filter'}
                      </div>
                      <div className="mt-1 text-xs text-slate-500">
                        {schedulableServices.length === 0
                          ? 'Register a Snowflake or Power BI service first, then create an automated ingestion schedule.'
                          : 'Set up hourly, daily, weekly, or custom cron schedules for your Snowflake or Power BI services.'}
                      </div>
                      {canManage && schedulableServices.length > 0 && schedules.length === 0 && (
                        <div className="mt-3">
                          <Button size="sm" onClick={() => onAdd(serviceFilter || undefined)}>
                            <Plus className="h-3.5 w-3.5" /> Add Schedule
                          </Button>
                        </div>
                      )}
                    </td>
                  </tr>
                )}
                {filtered.map((s) => (
                  <tr key={s.id} className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
                    <td className="px-4 py-3">
                      <div className="min-w-0">
                        <div className="truncate font-medium">{s.name}</div>
                        {s.description && (
                          <div className="truncate text-xs text-slate-500">{s.description}</div>
                        )}
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-col gap-0.5">
                        <span className="inline-flex items-center gap-1.5 text-xs font-medium">
                          <PlatformIcon platform={s.service_platform} className="h-4 w-4" />
                          {s.service_display_name}
                        </span>
                        <span className="font-mono text-[10px] text-slate-400">{s.service_name}</span>
                        {!s.service_is_enabled && (
                          <span className="inline-flex items-center gap-1 text-[10px] text-amber-600 dark:text-amber-400">
                            <AlertTriangle className="h-3 w-3" /> Service disabled
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <div className="text-xs font-medium text-slate-800 dark:text-slate-100">
                        {describeCron(s.cron_expr)}
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-slate-500">
                        <code className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[10px] dark:bg-slate-800">
                          {s.cron_expr}
                        </code>
                        <span>{s.timezone}</span>
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-col items-start gap-1">
                        <Badge
                          variant="palette"
                          className={s.is_enabled ? statusBadgeClass('enabled') : statusBadgeClass('disabled')}
                        >
                          {s.is_enabled ? 'enabled' : 'paused'}
                        </Badge>
                        {s.last_skip_reason && (
                          <span
                            title={`${s.last_skip_reason}${s.last_skipped_at ? ` (${formatDateTime(s.last_skipped_at)})` : ''}`}
                            className="inline-flex max-w-[180px] items-center gap-1 truncate text-[10px] text-amber-600 dark:text-amber-400"
                          >
                            <AlertTriangle className="h-3 w-3 shrink-0" />
                            <span className="truncate">{s.last_skip_reason}</span>
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-4 py-3 text-xs">
                      {s.is_enabled && s.next_run_at ? (
                        <div className="flex flex-col gap-0.5">
                          <span className="font-medium text-slate-700 dark:text-slate-200">
                            {relativeFutureTime(s.next_run_at)}
                          </span>
                          <span className="text-[10px] text-slate-400">{formatDateTime(s.next_run_at)}</span>
                        </div>
                      ) : (
                        <span className="text-slate-400">—</span>
                      )}
                    </td>
                    <td className="px-4 py-3">
                      {s.last_run_status ? (
                        <div className="flex w-fit flex-col items-start gap-0.5">
                          <Badge variant="palette" className={statusBadgeClass(s.last_run_status)}>
                            {s.last_run_status}
                          </Badge>
                          <span
                            className="text-[10px] text-slate-400"
                            title={s.last_run_at ? formatDateTime(s.last_run_at) : ''}
                          >
                            {s.last_run_at ? relativeTime(s.last_run_at) : ''}
                          </span>
                        </div>
                      ) : (
                        <span className="text-xs text-slate-400">Never run</span>
                      )}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap items-center justify-end gap-1">
                        {canManage && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={togglingId === s.id}
                            onClick={() => toggleMutation.mutate(s)}
                            title={s.is_enabled ? 'Pause schedule' : 'Enable schedule'}
                          >
                            {s.is_enabled ? (
                              <>
                                <Pause className="h-3.5 w-3.5" /> Pause
                              </>
                            ) : (
                              <>
                                <Play className="h-3.5 w-3.5" /> Resume
                              </>
                            )}
                          </Button>
                        )}
                        {canRun && (
                          <Button
                            size="sm"
                            disabled={triggeringId === s.id || !s.service_is_enabled}
                            onClick={() => triggerMutation.mutate(s)}
                            title="Trigger a run now"
                          >
                            <Zap className="h-3.5 w-3.5" /> {triggeringId === s.id ? 'Running…' : 'Trigger'}
                          </Button>
                        )}
                        {canManage && (
                          <>
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => onEdit(s)}
                              aria-label={`Edit ${s.name}`}
                            >
                              <Pencil className="h-3.5 w-3.5" />
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:hover:bg-rose-950/30"
                              onClick={() => setDeleteTarget(s)}
                              aria-label={`Delete ${s.name}`}
                            >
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
        title={`Delete Schedule — ${deleteTarget?.name ?? ''}`}
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
      >
        <div className="space-y-3 text-sm">
          <p>
            Are you sure you want to delete schedule <span className="font-medium">{deleteTarget?.name}</span> for{' '}
            <span className="font-mono text-xs">{deleteTarget?.service_name}</span>?
          </p>
          <p className="text-xs text-slate-500">
            Past ingestion runs and catalog assets remain untouched; automatic runs for this schedule will stop.
          </p>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>
              Cancel
            </Button>
            <Button
              variant="destructive"
              disabled={deleteMutation.isPending || !deleteTarget}
              onClick={() => deleteTarget && deleteMutation.mutate(deleteTarget.id)}
            >
              {deleteMutation.isPending ? 'Deleting…' : 'Delete Schedule'}
            </Button>
          </div>
        </div>
      </Modal>
    </>
  )
}
