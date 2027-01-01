import { lazy, Suspense, useCallback, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { CalendarClock, Plug, Plus } from 'lucide-react'
import { api } from '@/api/client'
import type { IngestionSchedule, Service } from '@/api/client'
import { ServicesTab } from '@/components/ingestion/services-tab'
import { SchedulesTab } from '@/components/ingestion/schedules-tab'
import { RunsTab } from '@/components/ingestion/runs-tab'
import { Button } from '@/components/ui'
import { ForbiddenPage } from '@/pages/errors'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'

const ServiceEditorDrawer = lazy(() => import('@/components/ingestion/service-editor-drawer'))
const DbtUploadDrawer = lazy(() => import('@/components/ingestion/dbt-upload-drawer'))
const ScheduleEditorDrawer = lazy(() => import('@/components/ingestion/schedule-editor-drawer'))

export default function IngestionPage() {
  const queryClient = useQueryClient()
  const canRun = usePermission('ingestion:run')
  const canRead = usePermission('ingestion:read')
  const canManageServices = usePermission('services:manage')
  const canAdmin = usePermission('admin:manage')
  const canAnywhere = useHasPermissionAnywhere('ingestion:run')
  const canAccess = canRun || canRead || canManageServices || canAdmin || canAnywhere
  const canManage = canRun || canManageServices || canAdmin

  const [tab, setTab] = useState<'services' | 'schedules' | 'runs'>('services')
  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<Service | null>(null)
  const [uploadTarget, setUploadTarget] = useState<Service | null>(null)
  const [scheduleOpen, setScheduleOpen] = useState(false)
  const [editingSchedule, setEditingSchedule] = useState<IngestionSchedule | null>(null)
  const [defaultScheduleServiceId, setDefaultScheduleServiceId] = useState<string | null>(null)
  const [scheduleFilterServiceId, setScheduleFilterServiceId] = useState<string>('')

  const services = useQuery({
    queryKey: ['services'],
    queryFn: () => api.services(),
    enabled: canAccess,
    retry: false,
  })
  const schedules = useQuery({
    queryKey: ['ingestion-schedules'],
    queryFn: () => api.ingestionSchedules(),
    enabled: canAccess,
    retry: false,
  })

  const serviceList = services.data?.services ?? []
  const scheduleList = schedules.data?.schedules ?? []
  const hasSchedulableService = serviceList.some((s) => s.platform === 'snowflake' || s.platform === 'powerbi')

  const refreshAll = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-schedules'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
  }, [queryClient])

  const openAddSchedule = useCallback((serviceId?: string) => {
    setEditingSchedule(null)
    setDefaultScheduleServiceId(serviceId ?? null)
    setScheduleOpen(true)
  }, [])

  const handleManageServiceSchedule = useCallback(
    (s: Service) => {
      if ((s.active_schedule_count ?? 0) > 0) {
        setScheduleFilterServiceId(s.id)
        setTab('schedules')
      } else if (canManage) {
        openAddSchedule(s.id)
      } else {
        setScheduleFilterServiceId(s.id)
        setTab('schedules')
      }
    },
    [canManage, openAddSchedule],
  )

  if (!canAccess) return <ForbiddenPage />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <Plug className="h-6 w-6 text-emerald-600" /> Ingestion
          </h1>
          <p className="text-sm text-slate-500">
            Manage connectors (services), automated schedules, and monitor ingestion runs.
          </p>
        </div>
        <div className="flex items-center gap-2">
          {canManage && tab === 'schedules' && (
            <Button disabled={!hasSchedulableService} onClick={() => openAddSchedule()}>
              <CalendarClock className="h-4 w-4" /> Add Schedule
            </Button>
          )}
          {canManage && tab !== 'schedules' && (
            <Button onClick={() => { setEditing(null); setFormOpen(true) }}>
              <Plus className="h-4 w-4" /> Add Service
            </Button>
          )}
        </div>
      </div>

      <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-1 dark:border-slate-700 dark:bg-slate-900">
        {(['services', 'schedules', 'runs'] as const).map((t) => (
          <button
            key={t}
            type="button"
            onClick={() => {
              if (t !== 'schedules') setScheduleFilterServiceId('')
              setTab(t)
            }}
            className={`rounded-md px-4 py-1.5 text-sm font-medium capitalize transition-colors ${
              tab === t
                ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100'
                : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
            }`}
          >
            {t === 'services'
              ? `Services (${serviceList.length})`
              : t === 'schedules'
                ? `Schedules (${scheduleList.length})`
                : 'Runs'}
          </button>
        ))}
      </div>

      {tab === 'services' && (
        <>
          <ServicesTab
            services={serviceList}
            isLoading={services.isLoading}
            canRun={canRun || canAdmin}
            onEdit={(s) => { setEditing(s); setFormOpen(true) }}
            onChanged={refreshAll}
            onUpload={(s) => setUploadTarget(s)}
            onShowRuns={() => setTab('runs')}
            onManageSchedule={handleManageServiceSchedule}
          />
          {!services.isLoading && serviceList.length > 0 && !serviceList.some((s) => s.platform === 'dbt') && (
            <p className="px-1 text-xs text-slate-500">
              Tip: add a <span className="font-medium">dbt</span> service (Add Service → dbt) to upload manifest/catalog artifacts from the UI.
            </p>
          )}
        </>
      )}

      {tab === 'schedules' && (
        <SchedulesTab
          key={scheduleFilterServiceId || 'all'}
          schedules={scheduleList}
          services={serviceList}
          isLoading={schedules.isLoading}
          canManage={canManage}
          canRun={canRun || canAdmin}
          initialServiceFilter={scheduleFilterServiceId}
          onAdd={openAddSchedule}
          onEdit={(s) => {
            setEditingSchedule(s)
            setDefaultScheduleServiceId(s.service_id)
            setScheduleOpen(true)
          }}
          onChanged={refreshAll}
          onShowRuns={() => setTab('runs')}
        />
      )}

      {tab === 'runs' && <RunsTab canRun={canRun || canAdmin || canRead} services={serviceList} />}

      {formOpen && (
        <Suspense fallback={null}>
          <ServiceEditorDrawer
            open={formOpen}
            editing={editing}
            services={serviceList}
            onClose={() => { setFormOpen(false); setEditing(null) }}
            onSaved={refreshAll}
            onUpload={(s) => { setFormOpen(false); setEditing(null); setUploadTarget(s) }}
          />
        </Suspense>
      )}

      {uploadTarget && (
        <Suspense fallback={null}>
          <DbtUploadDrawer
            open={Boolean(uploadTarget)}
            service={uploadTarget}
            onClose={() => setUploadTarget(null)}
            onUploaded={() => {
              refreshAll()
              setTab('runs')
            }}
          />
        </Suspense>
      )}

      {scheduleOpen && (
        <Suspense fallback={null}>
          <ScheduleEditorDrawer
            open={scheduleOpen}
            editing={editingSchedule}
            defaultServiceId={defaultScheduleServiceId}
            services={serviceList}
            onClose={() => {
              setScheduleOpen(false)
              setEditingSchedule(null)
              setDefaultScheduleServiceId(null)
            }}
            onSaved={refreshAll}
          />
        </Suspense>
      )}
    </div>
  )
}
