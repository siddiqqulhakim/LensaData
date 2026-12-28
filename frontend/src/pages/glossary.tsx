import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Plus, Search, TriangleAlert } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { GlossaryTermCreate } from '@/api/client'
import { useAuth, useHasPermissionAnywhere } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, Input } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { domainBadgeClass, glossaryStatusBadgeClass } from '@/lib/badges'
import Modal from '@/components/modal'
import { useToast } from '@/components/toast'
import { ForbiddenPage } from '@/pages/errors'

export default function GlossaryPage() {
  const { me } = useAuth()
  const canRead = useHasPermissionAnywhere('metadata:read')
  const canWrite = useHasPermissionAnywhere('metadata:write')
  const readDomains = me?.domain_permissions.filter((d) => d.permissions.includes('metadata:read')) ?? []
  const writableDomains = me?.domain_permissions.filter((d) => d.permissions.includes('metadata:write')) ?? []

  const queryClient = useQueryClient()
  const toast = useToast()
  const [qInput, setQInput] = useState('')
  const [q, setQ] = useState('')
  const [domain, setDomain] = useState('')
  const [status, setStatus] = useState('')
  const [modalOpen, setModalOpen] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [csv, setCsv] = useState('')
  const [form, setForm] = useState<GlossaryTermCreate>({
    name: '',
    definition: '',
    domain: readDomains[0]?.domain_slug ?? 'default',
    synonyms: [],
  })

  useEffect(() => {
    const t = setTimeout(() => setQ(qInput.trim()), 300)
    return () => clearTimeout(t)
  }, [qInput])

  const list = useQuery({
    queryKey: ['glossary-terms', q, domain, status],
    queryFn: () => api.glossaryTerms({ q: q || undefined, domain: domain || undefined, status: status || undefined, limit: 100 }),
    enabled: canRead,
    retry: false,
  })

  const create = useMutation({
    mutationFn: (body: GlossaryTermCreate) => api.glossaryCreate(body),
    onSuccess: async () => {
      setModalOpen(false)
      setError(null)
      toast.success('Glossary term submitted for approval.')
      setForm({ name: '', definition: '', domain: readDomains[0]?.domain_slug ?? 'default', synonyms: [] })
      setCsv('')
      await queryClient.invalidateQueries({ queryKey: ['glossary-terms'] })
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  if (!canRead && readDomains.length === 0) return <ForbiddenPage />

  const submit = () => {
    if (!form.name.trim() || !form.definition.trim() || !form.domain) {
      setError('name, definition and domain are required')
      return
    }
    const synonyms = csv.split(',').map((s) => s.trim()).filter(Boolean)
    create.mutate({ ...form, synonyms })
  }

  const terms = list.data?.terms ?? []

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Glossary</h1>
          <p className="text-sm text-slate-500">Business glossary terms and approval workflow.</p>
        </div>
        {canWrite && (
          <Button onClick={() => setModalOpen(true)}>
            <Plus className="h-4 w-4" /> Propose Term
          </Button>
        )}
      </div>

      <Card>
        <CardContent className="flex flex-col gap-3 p-4 md:flex-row md:items-center">
          <div className="relative flex-1">
            <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
            <Input value={qInput} onChange={(e) => setQInput(e.target.value)} placeholder="Search glossary terms…" className="h-10 pl-9 text-sm" />
          </div>
          <SelectMenu
            value={domain}
            onValueChange={setDomain}
            ariaLabel="Filter domain"
            size="md"
            className="w-[200px]"
            options={[{ value: '', label: 'All domains' }, ...readDomains.map((d) => ({ value: d.domain_slug, label: d.domain_name || d.domain_slug }))]}
          />
          <SelectMenu
            value={status}
            onValueChange={setStatus}
            ariaLabel="Filter status"
            size="md"
            className="w-[180px]"
            options={[{ value: '', label: 'Any status' }, ...['draft', 'pending_approval', 'approved', 'deprecated', 'archived'].map((s) => ({ value: s, label: s }))]}
          />
          {(qInput || domain || status) && (
            <button
              type="button"
              onClick={() => { setQInput(''); setDomain(''); setStatus('') }}
              className="h-10 rounded-md px-2.5 text-xs font-medium text-emerald-700 hover:bg-emerald-50 dark:text-emerald-400 dark:hover:bg-emerald-950/40"
            >
              Reset filters
            </button>
          )}
        </CardContent>
      </Card>

      {list.isError && (
        <Card>
          <CardContent className="flex items-center gap-2 p-4 text-sm text-red-600">
            <TriangleAlert className="h-4 w-4" />
            {list.error instanceof ApiError && list.error.status === 403
              ? '403 Forbidden — no metadata:read access.'
              : (list.error as Error).message}
          </CardContent>
        </Card>
      )}

      <Card>
        <CardContent className="p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="w-[28%] px-4 py-2.5 font-medium">Name</th>
                  <th className="px-4 py-2.5 font-medium">Definition</th>
                  <th className="w-[12%] px-4 py-2.5 font-medium">Domain</th>
                  <th className="w-[16%] px-4 py-2.5 font-medium">Status</th>
                  <th className="w-[9%] px-4 py-2.5 text-right font-medium">Version</th>
                </tr>
              </thead>
              <tbody>
                {list.isLoading && [0, 1, 2, 3].map((i) => (
                  <tr key={i} className="animate-pulse border-b border-slate-100 last:border-0 dark:border-slate-800/70">
                    <td className="px-4 py-3"><div className="h-4 w-36 rounded bg-slate-200 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-3 w-64 rounded bg-slate-100 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-5 w-16 rounded-full bg-slate-100 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="h-5 w-20 rounded-full bg-slate-100 dark:bg-slate-800" /></td>
                    <td className="px-4 py-3"><div className="ml-auto h-4 w-6 rounded bg-slate-100 dark:bg-slate-800" /></td>
                  </tr>
                ))}
                {!list.isLoading && terms.length === 0 && (
                  <tr>
                    <td colSpan={5} className="px-4 py-12 text-center">
                      <div className="text-sm font-medium text-slate-600 dark:text-slate-300">No glossary terms found</div>
                      <div className="mt-1 text-xs text-slate-500">Try a different search or propose a new term.</div>
                    </td>
                  </tr>
                )}
                {terms.map((t) => (
                  <tr key={t.id} className="border-b border-slate-100 last:border-0 hover:bg-slate-50 dark:border-slate-800/70 dark:hover:bg-slate-800/40">
                    <td className="px-4 py-2.5">
                      <Link to={`/glossary/${t.id}`} className="font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                        {t.name}
                      </Link>
                      {t.slug && t.slug.toLowerCase() !== t.name.toLowerCase() && (
                        <div className="font-mono text-[11px] text-slate-400">{t.slug}</div>
                      )}
                    </td>
                    <td className="max-w-md px-4 py-2.5 text-slate-600 dark:text-slate-300">
                      <div className="line-clamp-2">{t.definition}</div>
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={domainBadgeClass(t.domain_slug)}>{t.domain_name || t.domain_slug}</Badge>
                    </td>
                    <td className="px-4 py-2.5">
                      <Badge variant="palette" className={glossaryStatusBadgeClass(t.status)}>{t.status}</Badge>
                    </td>
                    <td className="px-4 py-2.5 text-right tabular-nums">v{t.version}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>

      <Modal title="Propose New Term" open={modalOpen} onClose={() => setModalOpen(false)}>
        <div className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Name *</label>
            <Input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="e.g. Order Value" />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Definition *</label>
            <textarea
              value={form.definition}
              onChange={(e) => setForm({ ...form, definition: e.target.value })}
              rows={3}
              className="w-full rounded-md border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900"
            />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Domain *</label>
            <SelectMenu
              value={form.domain}
              onValueChange={(v) => setForm({ ...form, domain: v })}
              ariaLabel="Domain"
              options={(writableDomains.length ? writableDomains : readDomains).map((d) => ({ value: d.domain_slug, label: d.domain_name || d.domain_slug }))}
            />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-500">Synonyms (comma-separated)</label>
            <Input value={csv} onChange={(e) => setCsv(e.target.value)} placeholder="order amount, total value" />
          </div>
          {error && <p className="text-sm text-red-600">{error}</p>}
          <div className="flex justify-end gap-2 pt-1">
            <Button variant="outline" onClick={() => setModalOpen(false)}>Cancel</Button>
            <Button disabled={create.isPending} onClick={submit}>{create.isPending ? 'Submitting…' : 'Submit for Approval'}</Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
