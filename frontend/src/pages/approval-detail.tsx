import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { ArrowLeft, Check, TriangleAlert, X } from 'lucide-react'
import { requestTypeLabel } from '@/lib/badges'
import { formatDateTime, relativeTime } from '@/lib/utils'
import { api, ApiError } from '@/api/client'
import type { ApprovalStep } from '@/api/client'
import { useAuth } from '@/hooks/auth'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { approvalStatusBadgeClass, domainBadgeClass, stepStatusBadgeClass } from '@/lib/badges'
import Modal from '@/components/modal'
import { ForbiddenPage } from '@/pages/errors'

function StepCard({ step }: { step: ApprovalStep }) {
  return (
    <div className="flex items-start gap-3 rounded-lg border border-slate-200 p-3 dark:border-slate-800">
      <div className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-full text-xs font-bold ${
        step.status === 'approved' ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/50 dark:text-emerald-300'
          : step.status === 'rejected' ? 'bg-rose-100 text-rose-700 dark:bg-rose-900/50 dark:text-rose-300'
            : 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300'
      }`}>
        {step.step_order}
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm font-medium">Step {step.step_order}: {step.required_role === 'data_steward' ? 'Data Steward' : 'Data Owner'}</span>
          <Badge variant="palette" className={stepStatusBadgeClass(step.status)}>{step.status}</Badge>
        </div>
        {step.decided_by_name && (
          <div className="mt-1 text-xs text-slate-500">by {step.decided_by_name}{step.decided_at ? ` · ${relativeTime(step.decided_at)}` : ''}</div>
        )}
        {step.comment && <p className="mt-1 text-xs text-slate-600 dark:text-slate-300">“{step.comment}”</p>}
      </div>
    </div>
  )
}

export default function ApprovalDetailPage() {
  const { id } = useParams<{ id: string }>()
  const { me } = useAuth()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [error, setError] = useState<string | null>(null)
  const [rejectOpen, setRejectOpen] = useState(false)
  const [comment, setComment] = useState('')

  const detail = useQuery({
    queryKey: ['approval', id],
    queryFn: () => api.approval(id!),
    enabled: Boolean(id),
    retry: false,
  })

  const refresh = async () => {
    await queryClient.invalidateQueries({ queryKey: ['approval', id] })
    await queryClient.invalidateQueries({ queryKey: ['approvals'] })
  }

  const decide = useMutation({
    mutationFn: (d: 'approve' | 'reject') => api.approvalDecision(id!, d, d === 'reject' ? comment.trim() : undefined),
    onSuccess: async () => {
      setRejectOpen(false)
      setComment('')
      setError(null)
      await refresh()
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const cancel = useMutation({
    mutationFn: () => api.approvalCancel(id!),
    onSuccess: async () => {
      setError(null)
      await refresh()
      navigate('/approvals')
    },
    onError: (err) => setError(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  if (detail.isError && detail.error instanceof ApiError && detail.error.status === 403) return <ForbiddenPage />
  if (detail.isLoading) return <div className="animate-pulse space-y-4"><div className="h-4 w-40 rounded bg-slate-200 dark:bg-slate-800" /><div className="h-44 rounded-xl bg-slate-100 dark:bg-slate-800/60" /><div className="h-36 rounded-xl bg-slate-100 dark:bg-slate-800/60" /></div>
  if (!detail.data) {
    return (
      <div className="space-y-4">
        <Link to="/approvals" className="text-sm text-emerald-700 hover:underline dark:text-emerald-400">← Back to Approvals</Link>
        <Card><CardContent className="flex items-center gap-2 p-6 text-sm text-red-600"><TriangleAlert className="h-4 w-4" /> Approval request not found.</CardContent></Card>
      </div>
    )
  }

  const { request, steps, diff, target } = detail.data
  const pending = request.status === 'pending_steward' || request.status === 'pending_owner'
  const requiredRole = request.status === 'pending_steward' ? 'data_steward' : 'data_owner'
  const isAdmin = Boolean(me?.role_bindings.some((b) => b.role === 'admin' && !b.domain_id))
  const hasRole = Boolean(me?.role_bindings.some((b) => b.role === requiredRole && (!b.domain_id || b.domain_slug === request.domain_slug)))
  const canDecide = pending && (isAdmin || hasRole)
  const isRequester = me?.user.id === request.requested_by
  const canCancel = pending && (isRequester || isAdmin)

  return (
    <div className="space-y-5">
      <Link to="/approvals" className="inline-flex items-center gap-1 text-sm text-emerald-700 hover:underline dark:text-emerald-400">
        <ArrowLeft className="h-4 w-4" /> Back to Approvals
      </Link>

      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
              <CardTitle className="text-xl">{requestTypeLabel(request.request_type)}</CardTitle>
              <div className="mt-1 text-sm text-slate-700 dark:text-slate-300">
                {target?.target_type === 'catalog_asset' ? (
                  <>
                    Change to asset:{' '}
                    {target.target_id ? (
                      <Link to={target.asset_key ? `/table/${encodeURIComponent(target.asset_key)}/schema` : `/discover/assets/${target.target_id}`} className="font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                        {target.target_name || target.asset_key}
                      </Link>
                    ) : (
                      <span className="font-medium">{target.target_name}</span>
                    )}
                    {target.asset_key && <span className="ml-1.5 break-all font-mono text-xs text-slate-500">{target.asset_key}</span>}
                    {target.asset_type && <Badge variant="secondary" className="ml-1.5">{target.asset_type}</Badge>}
                  </>
                ) : target?.target_type === 'glossary_term' ? (
                  <>
                    Glossary term:{' '}
                    {target.target_id ? (
                      <Link to={`/glossary/${target.target_id}`} className="font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                        {target.target_name}
                      </Link>
                    ) : (
                      <span className="font-medium">{target.target_name}</span>
                    )}
                    {target.slug && <span className="ml-1.5 font-mono text-xs text-slate-500">{target.slug}</span>}
                  </>
                ) : (
                  <span className="font-medium">{target?.target_name || request.target_type}</span>
                )}
              </div>
              <div className="mt-1 text-xs text-slate-500">
                Requested by {request.requested_by_name} · <span title={request.created_at ? formatDateTime(request.created_at) : ''}>{request.created_at ? relativeTime(request.created_at) : '—'}</span>
              </div>
            </div>
            <div className="flex items-center gap-1.5">
              <Badge variant="palette" className={domainBadgeClass(request.domain_slug)}>{String(request.domain_name || request.domain_slug)}</Badge>
              <Badge variant="palette" className={approvalStatusBadgeClass(request.status)}>{request.status}</Badge>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid gap-2 sm:grid-cols-2">
            {steps.map((s) => <StepCard key={s.id} step={s} />)}
          </div>
          {error && (
            <div className="rounded-md border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300">
              <p>{error}</p>
              {error.includes('409') && (request.status ?? '').startsWith('pending') && (
                <p className="mt-1 text-xs">
                  This ticket conflicts with a newer version of the target (stale base_version). Reject it or cancel it and propose a fresh update.
                </p>
              )}
            </div>
          )}
          <div className="flex flex-wrap gap-2">
            {canDecide && (
              <>
                <Button disabled={decide.isPending} onClick={() => decide.mutate('approve')}>
                  <Check className="h-4 w-4" /> Approve
                </Button>
                <Button variant="destructive" disabled={decide.isPending} onClick={() => { setError(null); setRejectOpen(true) }}>
                  <X className="h-4 w-4" /> Reject
                </Button>
              </>
            )}
            {canCancel && (
              <Button variant="outline" disabled={cancel.isPending} onClick={() => cancel.mutate()}>
                Cancel Request
              </Button>
            )}
            {pending && !canDecide && (
              <p className="text-xs text-slate-500">
                Waiting for a <span className="font-medium">{requiredRole}</span> in domain <span className="font-medium">{String(request.domain_name || request.domain_slug)}</span> (or a global admin).
              </p>
            )}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader><CardTitle className="text-base">Proposed changes</CardTitle></CardHeader>
        <CardContent>
          {diff.length === 0 && <p className="text-sm text-slate-500">No field-level diff available.</p>}
          {diff.length > 0 && (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <thead className="border-b border-slate-200 text-left text-xs uppercase text-slate-500 dark:border-slate-800">
                  <tr>
                    <th className="px-3 py-2 font-medium">Field</th>
                    <th className="px-3 py-2 font-medium">Current</th>
                    <th className="px-3 py-2 font-medium">Proposed</th>
                  </tr>
                </thead>
                <tbody>
                  {diff.map((d, i) => (
                    <tr key={`${d.field}-${i}`} className="border-b border-slate-100 last:border-0 dark:border-slate-800/70">
                      <td className="px-3 py-2 font-mono text-xs">{d.field}</td>
                      <td className="px-3 py-2 text-red-700 dark:text-red-400">{d.from == null || d.from === '' ? '—' : String(d.from)}</td>
                      <td className="px-3 py-2 text-green-700 dark:text-green-400">{d.to == null || d.to === '' ? '—' : String(d.to)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {diff.length === 0 && (
            <pre className="mt-2 overflow-x-auto rounded bg-slate-50 p-3 text-xs dark:bg-slate-800">{JSON.stringify(request.payload, null, 2)}</pre>
          )}
        </CardContent>
      </Card>

      <Modal title="Reject Approval" open={rejectOpen} onClose={() => setRejectOpen(false)}>
        <div className="space-y-3">
          <label className="block text-xs font-medium text-slate-500">Reason (required)</label>
          <textarea
            value={comment}
            onChange={(e) => setComment(e.target.value)}
            rows={3}
            placeholder="Explain why the request is rejected…"
            className="w-full rounded-md border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900"
          />
          {error && (
            <div className="rounded-md border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300">
              <p>{error}</p>
              {error.includes('409') && (request.status ?? '').startsWith('pending') && (
                <p className="mt-1 text-xs">
                  This ticket conflicts with a newer version of the target (stale base_version). Reject it or cancel it and propose a fresh update.
                </p>
              )}
            </div>
          )}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setRejectOpen(false)}>Cancel</Button>
            <Button variant="destructive" disabled={!comment.trim() || decide.isPending} onClick={() => decide.mutate('reject')}>Reject</Button>
          </div>
        </div>
      </Modal>
    </div>
  )
}
