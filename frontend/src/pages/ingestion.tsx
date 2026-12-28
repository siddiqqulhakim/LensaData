import { useCallback, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, Clock, FileJson, Info, RefreshCw, Trash2, UploadCloud, XCircle } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { IngestionRun } from '@/api/client'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { statusBadgeClass } from '@/lib/badges'
import { useToast } from '@/components/toast'
import { ForbiddenPage } from '@/pages/errors'
import { useHasPermissionAnywhere, usePermission } from '@/hooks/auth'
import { formatDateTime, relativeTime } from '@/lib/utils'

const PLATFORMS = ['', 'snowflake', 'postgres', 'bigquery', 'duckdb', 'spark']

function bytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

function statusBadge(status: string) {
  return <Badge variant="palette" className={statusBadgeClass(status)}>{status}</Badge>
}

function DropZone({
  label,
  required,
  file,
  onPick,
  onClear,
}: {
  label: string
  required: boolean
  file: File | null
  onPick: (f: File | null) => void
  onClear: () => void
}) {
  const inputRef = useRef<HTMLInputElement | null>(null)
  const [dragOver, setDragOver] = useState(false)
  return (
    <div
      onDragOver={(e) => { e.preventDefault(); setDragOver(true) }}
      onDragLeave={() => setDragOver(false)}
      onDrop={(e) => {
        e.preventDefault()
        setDragOver(false)
        const f = e.dataTransfer.files?.[0]
        if (f) onPick(f)
      }}
      className={`relative rounded-lg border-2 border-dashed p-3 transition-colors ${
        dragOver ? 'border-emerald-500 bg-emerald-50/50 dark:bg-emerald-950/20' : file ? 'border-emerald-300 bg-emerald-50/40 dark:border-emerald-800 dark:bg-emerald-950/10' : 'border-slate-300 dark:border-slate-700'
      }`}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <FileJson className="h-4 w-4 text-slate-400" />
          <span className="text-sm font-medium">{label}</span>
          <Badge variant={required ? 'default' : 'outline'} className="!text-[10px]">{required ? 'Required' : 'Optional'}</Badge>
        </div>
        {file && (
          <button type="button" onClick={onClear} aria-label={`Remove ${label}`} className="text-slate-400 hover:text-red-600">
            <Trash2 className="h-4 w-4" />
          </button>
        )}
      </div>
      <input
        ref={inputRef}
        type="file"
        accept=".json,application/json"
        className="hidden"
        onChange={(e) => onPick(e.target.files?.[0] ?? null)}
      />
      <div className="mt-2 flex items-center justify-between gap-2">
        {file ? (
          <span className="truncate text-xs text-slate-600 dark:text-slate-300">{file.name} · {bytes(file.size)}</span>
        ) : (
          <span className="text-xs text-slate-500">Drop a .json file or</span>
        )}
        <Button type="button" size="sm" variant="outline" onClick={() => inputRef.current?.click()}>
          Choose file
        </Button>
      </div>
    </div>
  )
}

function RunRow({ run }: { run: IngestionRun }) {
  const icon =
    run.status === 'completed' ? <CheckCircle2 className="h-4 w-4 text-emerald-600" /> :
    run.status === 'failed' ? <XCircle className="h-4 w-4 text-red-500" /> :
    <Clock className="h-4 w-4 text-slate-400" />
  return (
    <tr className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
      <td className="px-4 py-2.5">
        <div className="flex items-center gap-1.5">
          {icon}
          <span className="truncate font-mono text-[11px]" title={run.run_id}>{run.run_id}</span>
        </div>
      </td>
      <td className="px-4 py-2.5"><Badge variant="secondary">{run.source_type}</Badge></td>
      <td className="px-4 py-2.5 text-xs">{run.uploaded_by_name ?? '—'}</td>
      <td className="px-4 py-2.5">{statusBadge(run.status)}</td>
      <td className="px-4 py-2.5 text-right tabular-nums">{run.assets_upserted}</td>
      <td className="px-4 py-2.5 text-right tabular-nums">{run.edges_upserted}</td>
      <td className="px-4 py-2.5 text-xs text-slate-500" title={run.started_at ? formatDateTime(run.started_at) : ''}>{run.started_at ? relativeTime(run.started_at) : '—'}</td>
      <td className="px-4 py-2.5 text-xs text-slate-500" title={run.finished_at ? formatDateTime(run.finished_at) : ''}>{run.finished_at ? relativeTime(run.finished_at) : '—'}</td>
      <td className="max-w-[220px] truncate px-4 py-2.5 text-xs text-red-600 dark:text-red-400" title={run.error_message ?? ''}>{run.error_message ?? '—'}</td>
    </tr>
  )
}

export default function IngestionPage() {
  const toast = useToast()
  const queryClient = useQueryClient()
  const canRun = usePermission('ingestion:run')
  const canAdmin = usePermission('admin:manage')
  const canAnywhere = useHasPermissionAnywhere('ingestion:run')
  const [manifest, setManifest] = useState<File | null>(null)
  const [catalog, setCatalog] = useState<File | null>(null)
  const [runResults, setRunResults] = useState<File | null>(null)
  const [platform, setPlatform] = useState('')
  const [serviceName, setServiceName] = useState('')

  const runs = useQuery({
    queryKey: ['ingestion-runs'],
    queryFn: () => api.ingestionRuns({ limit: 50 }),
    enabled: canRun || canAdmin || canAnywhere,
    retry: false,
    refetchInterval: (query) => {
      const data = query.state.data
      const active = data?.runs?.some((r) => r.status === 'queued' || r.status === 'running')
      return active ? 3000 : false
    },
  })

  const upload = useMutation({
    mutationFn: () => {
      const form = new FormData()
      form.append('manifest', manifest!)
      if (catalog) form.append('catalog', catalog)
      if (runResults) form.append('run_results', runResults)
      if (platform) form.append('platform', platform)
      const svc = serviceName.trim() || (platform === 'snowflake' ? 'amman_snowflake' : '')
      if (svc) form.append('service_name', svc)
      return api.ingestionDbtUpload(form)
    },
    onSuccess: async (res) => {
      toast.success(`Upload accepted — run ${res.run_id.slice(0, 8)}… queued`)
      setManifest(null)
      setCatalog(null)
      setRunResults(null)
      setPlatform('')
      setServiceName('')
      await queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] })
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const refresh = useCallback(() => { void queryClient.invalidateQueries({ queryKey: ['ingestion-runs'] }) }, [queryClient])

  if (!canRun && !canAdmin && !canAnywhere) return <ForbiddenPage />

  const allRuns = runs.data?.runs ?? []

  return (
    <div className="space-y-5">
      <div>
        <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
          <UploadCloud className="h-6 w-6 text-emerald-600" /> Ingestion
        </h1>
        <p className="text-sm text-slate-500">Upload dbt artifacts to ingest metadata into the catalog.</p>
      </div>

      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2 space-y-0">
          <CardTitle className="text-base">dbt Artifact Upload</CardTitle>
          <span className="inline-flex items-center gap-1 rounded-full border border-sky-200 bg-sky-50 px-2.5 py-0.5 text-[11px] font-medium text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300">
            <Info className="h-3 w-3" /> dbt supported · additional connectors coming soon
          </span>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid gap-3 md:grid-cols-3">
            <DropZone label="manifest.json" required file={manifest} onPick={setManifest} onClear={() => setManifest(null)} />
            <DropZone label="catalog.json" required={false} file={catalog} onPick={setCatalog} onClear={() => setCatalog(null)} />
            <DropZone label="run_results.json" required={false} file={runResults} onPick={setRunResults} onClear={() => setRunResults(null)} />
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Platform</label>
              <SelectMenu
                value={platform}
                onValueChange={setPlatform}
                ariaLabel="Platform"
                className="w-[200px]"
                options={[{ value: '', label: 'Auto-detect from manifest' }, ...PLATFORMS.filter(Boolean).map((p) => ({ value: p, label: p }))]}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500" htmlFor="service-name">Service name (FQN prefix)</label>
              <input
                id="service-name"
                value={serviceName}
                onChange={(e) => setServiceName(e.target.value.toLowerCase())}
                placeholder={platform === 'snowflake' ? 'amman_snowflake (default)' : 'defaults to platform'}
                className="h-9 w-56 rounded-md border border-slate-200 bg-white px-2 text-sm dark:border-slate-700 dark:bg-slate-900"
              />
            </div>
            <Button className="mt-5" disabled={!manifest || upload.isPending} onClick={() => upload.mutate()}>
              <UploadCloud className="h-4 w-4" /> {upload.isPending ? 'Uploading…' : 'Start dbt Ingestion'}
            </Button>
          </div>
          {upload.isError && (
            <p className="text-sm text-rose-600">
              {upload.error instanceof ApiError ? `${upload.error.status} ${upload.error.message}` : String(upload.error)}
            </p>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
          <CardTitle className="text-base">Ingestion Run History</CardTitle>
          <Button size="sm" variant="outline" onClick={refresh}><RefreshCw className="h-3.5 w-3.5" /> Refresh</Button>
        </CardHeader>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Run ID</th>
                  <th className="px-4 py-2.5 font-medium">Source</th>
                  <th className="px-4 py-2.5 font-medium">Uploaded By</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 font-medium text-right">Assets</th>
                  <th className="px-4 py-2.5 font-medium text-right">Edges</th>
                  <th className="px-4 py-2.5 font-medium">Started</th>
                  <th className="px-4 py-2.5 font-medium">Finished</th>
                  <th className="px-4 py-2.5 font-medium">Error</th>
                </tr>
              </thead>
              <tbody>
                {runs.isLoading && <tr><td colSpan={9} className="px-4 py-8 text-center text-slate-500">Loading runs…</td></tr>}
                {!runs.isLoading && allRuns.length === 0 && (
                  <tr>
                    <td colSpan={9} className="px-4 py-12 text-center">
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No ingestion runs yet</div>
                      <div className="mt-1 text-xs text-slate-500">Upload a dbt manifest.json above to get started.</div>
                    </td>
                  </tr>
                )}
                {allRuns.map((r) => <RunRow key={r.id} run={r} />)}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
      {canAdmin ? null : null}
    </div>
  )
}