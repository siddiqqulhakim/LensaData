import { clsx, type ClassValue } from 'clsx'

export function cn(...inputs: ClassValue[]) {
  return clsx(inputs)
}

/** Natural relative time, e.g. "12 minutes ago"; falls back to short date for older timestamps. */
export function relativeTime(value?: string | null): string {
  if (!value) return '—'
  const then = new Date(value)
  if (Number.isNaN(then.getTime())) return '—'
  const diffSec = Math.round((Date.now() - then.getTime()) / 1000)
  if (diffSec < 0) return formatDateTime(value)
  if (diffSec < 45) return 'just now'
  if (diffSec < 3600) {
    const m = Math.max(1, Math.round(diffSec / 60))
    return `${m} minute${m === 1 ? '' : 's'} ago`
  }
  if (diffSec < 86400) {
    const h = Math.round(diffSec / 3600)
    return `${h} hour${h === 1 ? '' : 's'} ago`
  }
  if (diffSec < 604800) {
    const d = Math.round(diffSec / 86400)
    return `${d} day${d === 1 ? '' : 's'} ago`
  }
  return formatDateTime(value)
}

/** Short, readable date/time for tooltips and tables. */
export function formatDateTime(value?: string | null): string {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleString(undefined, {
    day: '2-digit',
    month: 'short',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
}

/** Determine whether the user has a permission globally or in a specific domain. */
export function hasPermission(
  permissions: string[] | undefined,
  domainPermissions: Array<{ domain_id: string; permissions: string[]; domain_slug?: string }> | undefined,
  permission: string,
  domainId?: string | null,
): boolean {
  if (domainId) {
    const dp = domainPermissions?.find((d) => d.domain_id === domainId)
    return Boolean(dp?.permissions.includes(permission))
  }
  return Boolean(permissions?.includes(permission))
}
