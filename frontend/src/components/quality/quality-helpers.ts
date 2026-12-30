import { qualityStatusBadgeClass } from '@/lib/badges'

export function qualityTestStatusLabel(status?: string | null): string {
  if (!status || status === 'not_run') return 'Not Run (Manifest Only)'
  return status
}

export function qualityTestStatusBadgeClass(status?: string | null): string {
  if (status === 'not_run' || status === 'skipped') {
    return 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'
  }
  return qualityStatusBadgeClass(status)
}
