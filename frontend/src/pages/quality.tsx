import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import { useAuth, useHasPermissionAnywhere } from '@/hooks/auth'
import { Button, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import QualityExplorer from '@/components/quality-explorer'
import Modal from '@/components/modal'
import { ForbiddenPage } from '@/pages/errors'

const TYPES = ['freshness', 'row_count_min', 'not_null', 'unique', 'schema_drift', 'custom']
const STATUSES = ['pass', 'fail', 'warn', 'error', 'skipped', 'not_run', 'unknown']
const DIMENSIONS = ['', 'completeness', 'uniqueness', 'validity', 'accuracy', 'consistency', 'timeliness']

export default function QualityPage() {
  const { me } = useAuth()
  const canRead = useHasPermissionAnywhere('metadata:read')
  const canWrite = useHasPermissionAnywhere('metadata:write')
  const readDomains = me?.domain_permissions.filter((d) => d.permissions.includes('metadata:read')) ?? []

  const queryClient = useQueryClient()
  const [open, setOpen] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [form, setForm] = useState({
    asset_id: '', column_name: '', assertion_type: 'freshness', name: '', status: 'not_run',
    dimension: '', severity: '', blocking: 'false', threshold_pct: '',
  })

  const assets = useQuery({
    queryKey: ['quality-assets-picker'],
    queryFn: () => api.catalogAssets({ limit: 200 }),
    enabled: canWrite && open,
    retry: false,
  })
  const create = useMutation({
    mutationFn: () =>
      api.qualityCreate({
        asset_id: form.asset_id,
        column_name: form.column_name.trim() || undefined,
        assertion_type: form.assertion_type,
        name: form.name.trim(),
        status: form.status,
        dimension: form.dimension || undefined,
        severity: form.severity || undefined,
        blocking: form.blocking === '' ? undefined : form.blocking === 'true',
        threshold_pct: form.threshold_pct === '' ? undefined : Number(form.threshold_pct),
      }),
    onSuccess: async () => {
      setOpen(false)
      setError(null)
      setForm({ asset_id: '', column_name: '', assertion_type: 'freshness', name: '', status: 'not_run', dimension: '', severity: '', blocking: 'false', threshold_pct: '' })
      await queryClient.invalidateQueries({ queryKey: ['quality-assertions'] })
      await queryClient.invalidateQueries({ queryKey: ['quality-summary'] })
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  if (!canRead && readDomains.length === 0) return <ForbiddenPage />


  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Data Quality</h1>
          <p className="text-sm text-slate-500">Test cases attached to assets across all domains (dbt tests and manual assertions).</p>
        </div>
        {canWrite && (
          <Button onClick={() => { setError(null); setOpen(true) }}>
            <Plus className="h-4 w-4" /> New Assertion
          </Button>
        )}
      </div>

      <QualityExplorer showAssetColumn />

      <Modal title="New Quality Assertion" open={open} onClose={() => setOpen(false)}>
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Asset *</label>
            <SelectMenu
              value={form.asset_id}
              onValueChange={(v) => setForm({ ...form, asset_id: v })}
              ariaLabel="Asset"
              placeholder="Select asset…"
              options={[{ value: '', label: 'Select asset…' }, ...(assets.data?.assets ?? []).map((a) => ({ value: a.id, label: `${a.name} (${a.asset_key})` }))]}
            />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Assertion type</label>
              <SelectMenu
                value={form.assertion_type}
                onValueChange={(v) => setForm({ ...form, assertion_type: v })}
                ariaLabel="Assertion type"
                options={TYPES.map((t) => ({ value: t, label: t }))}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Status</label>
              <SelectMenu
                value={form.status}
                onValueChange={(v) => setForm({ ...form, status: v })}
                ariaLabel="Status"
                options={STATUSES.map((s) => ({ value: s, label: s }))}
              />
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
              <Input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="e.g. id_not_null" />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Column (optional)</label>
              <Input value={form.column_name} onChange={(e) => setForm({ ...form, column_name: e.target.value })} placeholder="e.g. id" />
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Dimension</label>
              <SelectMenu
                value={form.dimension}
                onValueChange={(v) => setForm({ ...form, dimension: v })}
                ariaLabel="Dimension"
                options={DIMENSIONS.map((d) => ({ value: d, label: d || '—' }))}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Severity</label>
              <SelectMenu
                value={form.severity}
                onValueChange={(v) => setForm({ ...form, severity: v })}
                ariaLabel="Severity"
                options={[{ value: '', label: '—' }, { value: 'error', label: 'error' }, { value: 'warn', label: 'warn' }]}
              />
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Blocking</label>
              <SelectMenu
                value={form.blocking}
                onValueChange={(v) => setForm({ ...form, blocking: v })}
                ariaLabel="Blocking"
                options={[{ value: 'false', label: 'false' }, { value: 'true', label: 'true' }]}
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-500">Threshold %</label>
              <Input type="number" value={form.threshold_pct} onChange={(e) => setForm({ ...form, threshold_pct: e.target.value })} placeholder="e.g. 95" />
            </div>
          </div>
          {error && <p className="text-sm text-rose-600">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setOpen(false)}>Cancel</Button>
            <Button disabled={!form.asset_id || !form.name.trim() || create.isPending} onClick={() => create.mutate()}>Create</Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}