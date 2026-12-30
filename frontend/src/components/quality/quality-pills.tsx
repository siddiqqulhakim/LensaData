import { Badge } from '@/components/ui'

export function SeverityPill({ severity }: { severity?: string | null }) {
  if (!severity) return null
  return (
    <Badge
      variant="palette"
      className={
        severity === 'error'
          ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300'
          : 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300'
      }
    >
      {severity}
    </Badge>
  )
}

export function BlockingPill({ blocking }: { blocking?: boolean | null }) {
  if (blocking === null || blocking === undefined) return null
  return (
    <Badge
      variant="palette"
      className={
        blocking
          ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300'
          : 'border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'
      }
    >
      {blocking ? 'blocking' : 'non-blocking'}
    </Badge>
  )
}
