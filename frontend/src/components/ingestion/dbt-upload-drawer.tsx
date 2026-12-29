import { useRef, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { FileJson, Trash2, UploadCloud, X } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { Service } from '@/api/client'
import { Badge, Button } from '@/components/ui'
import { PlatformIcon } from '@/components/platform-icon'
import { useToast } from '@/components/toast'

function bytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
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
        dragOver
          ? 'border-emerald-500 bg-emerald-50/50 dark:bg-emerald-950/20'
          : file
            ? 'border-emerald-300 bg-emerald-50/40 dark:border-emerald-800 dark:bg-emerald-950/10'
            : 'border-slate-300 dark:border-slate-700'
      }`}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <FileJson className="h-4 w-4 shrink-0 text-slate-400" />
          <span className="truncate text-sm font-medium">{label}</span>
          <Badge variant={required ? 'default' : 'outline'} className="!shrink-0 !text-[10px]">
            {required ? 'Required' : 'Optional'}
          </Badge>
        </div>
        {file && (
          <button type="button" onClick={onClear} aria-label={`Remove ${label}`} className="shrink-0 text-slate-400 hover:text-red-600">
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
          <span className="truncate text-xs text-slate-600 dark:text-slate-300" title={file.name}>
            {file.name} · {bytes(file.size)}
          </span>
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

/**
 * Contextual drawer for uploading dbt artifacts to a specific dbt service.
 * FQN prefix is bound to the service (target warehouse service when configured).
 */
export function DbtUploadDrawer({
  open,
  service,
  onClose,
  onUploaded,
}: {
  open: boolean
  service: Service | null
  onClose: () => void
  onUploaded: () => void
}) {
  const toast = useToast()
  const [manifest, setManifest] = useState<File | null>(null)
  const [catalog, setCatalog] = useState<File | null>(null)
  const [runResults, setRunResults] = useState<File | null>(null)

  // Reset picked files whenever the drawer opens for a (new) service.
  const lastKey = useRef<string>('__init__')
  const key = `${open ? 'open' : 'closed'}:${service?.id ?? ''}`
  if (key !== lastKey.current) {
    lastKey.current = key
    if (open) {
      setManifest(null)
      setCatalog(null)
      setRunResults(null)
    }
  }

  const upload = useMutation({
    mutationFn: () => {
      if (!service) throw new Error('No dbt service selected')
      const form = new FormData()
      form.append('manifest', manifest!)
      if (catalog) form.append('catalog', catalog)
      if (runResults) form.append('run_results', runResults)
      form.append('service_id', service.id)
      return api.ingestionDbtUpload(form)
    },
    onSuccess: (res) => {
      toast.success(`dbt ingestion queued — run ${res.run_id.slice(0, 8)}…`)
      setManifest(null)
      setCatalog(null)
      setRunResults(null)
      onUploaded()
      onClose()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  if (!open || !service) return null

  const prefix = service.target_service_name || service.name
  const errorMsg = upload.isError
    ? upload.error instanceof ApiError
      ? `${upload.error.status} ${upload.error.message}`
      : String(upload.error)
    : !manifest
      ? 'manifest.json is required.'
      : ''

  return (
    <div className="fixed inset-0 z-50 flex justify-end bg-black/40" onClick={onClose}>
      <div
        className="flex h-full w-full max-w-2xl flex-col border-l border-slate-200 bg-white shadow-2xl dark:border-slate-800 dark:bg-slate-950"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Sticky Header */}
        <div className="flex items-start justify-between gap-3 border-b border-slate-200 px-6 py-4 dark:border-slate-800">
          <div className="min-w-0">
            <h2 className="flex items-center gap-2 text-base font-semibold">
              <UploadCloud className="h-4 w-4 text-emerald-600" /> Upload dbt Artifacts
            </h2>
            <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-slate-500">
              <span className="truncate font-medium text-slate-700 dark:text-slate-200">{service.display_name}</span>
              <Badge variant="outline" className="inline-flex items-center gap-1 !text-[10px]">
                <PlatformIcon platform="dbt" className="h-3 w-3" /> dbt
              </Badge>
              {service.target_service_name && (
                <span className="inline-flex items-center gap-1 font-mono">
                  → <PlatformIcon platform="snowflake" className="h-3 w-3" /> {service.target_service_name}
                </span>
              )}
            </div>
          </div>
          <Button variant="ghost" size="icon" onClick={onClose} aria-label="Close">
            <X className="h-4 w-4" />
          </Button>
        </div>

        {/* Body */}
        <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
          {/* Target context strip (read-only) */}
          <section className="rounded-lg border border-slate-200 p-4 dark:border-slate-800">
            <h3 className="mb-3 text-xs font-semibold uppercase tracking-wider text-slate-500">Target Context</h3>
            <dl className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="min-w-0">
                <dt className="text-[11px] font-semibold uppercase tracking-wider text-slate-500">dbt Service</dt>
                <dd className="mt-0.5 truncate font-mono text-xs">{service.name}</dd>
              </div>
              <div className="min-w-0">
                <dt className="text-[11px] font-semibold uppercase tracking-wider text-slate-500">Target Service</dt>
                <dd className="mt-0.5 truncate font-mono text-xs">{service.target_service_name || '—'}</dd>
              </div>
              <div className="min-w-0">
                <dt className="text-[11px] font-semibold uppercase tracking-wider text-slate-500">FQN Prefix</dt>
                <dd className="mt-0.5 truncate font-mono text-xs text-emerald-700 dark:text-emerald-400">{prefix}</dd>
              </div>
            </dl>
            <p className="mt-3 text-[11px] text-slate-400">
              Assets are ingested under <span className="font-mono">{prefix}.&lt;database&gt;.&lt;schema&gt;.&lt;model&gt;</span>.
              The FQN prefix follows the service configuration automatically.
            </p>
          </section>

          {/* Drop zones */}
          <section className="space-y-3">
            <DropZone label="manifest.json" required file={manifest} onPick={setManifest} onClear={() => setManifest(null)} />
            <DropZone label="catalog.json" required={false} file={catalog} onPick={setCatalog} onClear={() => setCatalog(null)} />
            <DropZone label="run_results.json" required={false} file={runResults} onPick={setRunResults} onClear={() => setRunResults(null)} />
          </section>

          <p className="text-xs text-slate-500">
            After upload, ingestion runs in the background and posts chunked events to the catalog.
            Track progress and logs in the <span className="font-medium text-slate-700 dark:text-slate-300">Runs</span> tab.
          </p>
        </div>

        {/* Sticky Footer */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-slate-200 px-6 py-3.5 dark:border-slate-800">
          <div className="min-w-0 text-xs">
            {upload.isError ? (
              <span className="text-rose-600 dark:text-rose-400">{errorMsg}</span>
            ) : !manifest ? (
              <span className="text-slate-500">{errorMsg}</span>
            ) : (
              <span className="inline-flex items-center gap-1 text-slate-600 dark:text-slate-300">
                <FileJson className="h-3.5 w-3.5 text-emerald-600" /> manifest.json ready
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
            <Button type="button" disabled={!manifest || upload.isPending} onClick={() => upload.mutate()}>
              <UploadCloud className="h-4 w-4" /> {upload.isPending ? 'Uploading…' : 'Start dbt Ingestion'}
            </Button>
          </div>
        </div>
      </div>
    </div>
  )
}