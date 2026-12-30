import { lazy, Suspense, useCallback, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Plug, Plus } from 'lucide-react'
import { api } from '@/api/client'
import type { Service } from '@/api/client'
import { ServicesTab } from '@/components/ingestion/services-tab'
import { RunsTab } from '@/components/ingestion/runs-tab'
import { Button } from '@/components/ui'
import { ForbiddenPage } from '@/pages/errors'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'

const ServiceEditorDrawer = lazy(() => import('@/components/ingestion/service-editor-drawer'))
const DbtUploadDrawer = lazy(() => import('@/components/ingestion/dbt-upload-drawer'))

export default function IngestionPage() {
  const queryClient = useQueryClient()
  const canRun = usePermission('ingestion:run')
  const canAdmin = usePermission('admin:manage')
  const canAnywhere = useHasPermissionAnywhere('ingestion:run')
  const canManage = canRun || canAdmin || canAnywhere
  const [tab, setTab] = useState<'services' | 'runs'>('services')
  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<Service | null>(null)
  const [uploadTarget, setUploadTarget] = useState<Service | null>(null)

  const services = useQuery({
    queryKey: ['services'],
    queryFn: () => api.services(),
    enabled: canManage,
    retry: false,
  })
  const serviceList = services.data?.services ?? []

  const refreshAll = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ['services'] })
    void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
  }, [queryClient])

  if (!canManage) return <ForbiddenPage />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <Plug className="h-6 w-6 text-emerald-600" /> Ingestion
          </h1>
          <p className="text-sm text-slate-500">Manage connectors (services) and monitor ingestion runs.</p>
        </div>
        {canRun && (
          <Button onClick={() => { setEditing(null); setFormOpen(true) }}>
            <Plus className="h-4 w-4" /> Add Service
          </Button>
        )}
      </div>

      <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-1 dark:border-slate-700 dark:bg-slate-900">
        {(['services', 'runs'] as const).map((t) => (
          <button
            key={t}
            type="button"
            onClick={() => setTab(t)}
            className={`rounded-md px-4 py-1.5 text-sm font-medium capitalize transition-colors ${
              tab === t ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100' : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
            }`}
          >
            {t === 'services' ? `Services (${serviceList.length})` : 'Runs'}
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
          />
          {!services.isLoading && serviceList.length > 0 && !serviceList.some((s) => s.platform === 'dbt') && (
            <p className="px-1 text-xs text-slate-500">
              Tip: add a <span className="font-medium">dbt</span> service (Add Service → dbt) to upload manifest/catalog artifacts from the UI.
            </p>
          )}
        </>
      )}
      {tab === 'runs' && <RunsTab canRun={canRun || canAdmin} services={serviceList} />}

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
    </div>
  )
}
