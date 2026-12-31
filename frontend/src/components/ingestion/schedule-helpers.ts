export type SchedulePresetMode = 'hourly' | 'daily' | 'weekly' | 'custom'

export const WEEKDAYS: Array<{ value: number; short: string; label: string }> = [
  { value: 1, short: 'Mon', label: 'Monday' },
  { value: 2, short: 'Tue', label: 'Tuesday' },
  { value: 3, short: 'Wed', label: 'Wednesday' },
  { value: 4, short: 'Thu', label: 'Thursday' },
  { value: 5, short: 'Fri', label: 'Friday' },
  { value: 6, short: 'Sat', label: 'Saturday' },
  { value: 0, short: 'Sun', label: 'Sunday' },
]

export const COMMON_TIMEZONES: Array<{ value: string; label: string; description: string }> = [
  { value: 'Asia/Jakarta', label: 'Asia/Jakarta (WIB)', description: 'UTC+07:00' },
  { value: 'Asia/Makassar', label: 'Asia/Makassar (WITA)', description: 'UTC+08:00' },
  { value: 'Asia/Jayapura', label: 'Asia/Jayapura (WIT)', description: 'UTC+09:00' },
  { value: 'UTC', label: 'UTC', description: 'Coordinated Universal Time' },
  { value: 'Asia/Singapore', label: 'Asia/Singapore (SGT)', description: 'UTC+08:00' },
  { value: 'Asia/Tokyo', label: 'Asia/Tokyo (JST)', description: 'UTC+09:00' },
  { value: 'Australia/Sydney', label: 'Australia/Sydney', description: 'AEST / AEDT' },
  { value: 'Europe/London', label: 'Europe/London', description: 'GMT / BST' },
  { value: 'America/New_York', label: 'America/New_York', description: 'EST / EDT' },
  { value: 'America/Los_Angeles', label: 'America/Los_Angeles', description: 'PST / PDT' },
]

export const HOUR_INTERVALS = [1, 2, 3, 4, 6, 8, 12] as const

export interface SchedulePresetState {
  mode: SchedulePresetMode
  everyHours: number
  hour: number
  minute: number
  daysOfWeek: number[]
  customCron: string
}

export function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

export function buildCronFromPreset(p: SchedulePresetState): string {
  const m = Math.max(0, Math.min(59, Math.trunc(p.minute)))
  const h = Math.max(0, Math.min(23, Math.trunc(p.hour)))
  switch (p.mode) {
    case 'hourly':
      return p.everyHours <= 1 ? `${m} * * * *` : `${m} */${p.everyHours} * * *`
    case 'daily':
      return `${m} ${h} * * *`
    case 'weekly': {
      const days = p.daysOfWeek.length > 0 ? [...new Set(p.daysOfWeek)].sort((a, b) => a - b) : [1]
      return `${m} ${h} * * ${days.join(',')}`
    }
    case 'custom':
      return p.customCron.trim()
  }
}

export function parseCronToPreset(cronExpr: string): SchedulePresetState {
  const raw = cronExpr.trim()
  const parts = raw.split(/\s+/)
  const fallback: SchedulePresetState = {
    mode: 'custom',
    everyHours: 6,
    hour: 2,
    minute: 0,
    daysOfWeek: [1],
    customCron: raw || '0 2 * * *',
  }
  if (parts.length !== 5) return fallback
  const [minStr, hourStr, domStr, monthStr, dowStr] = parts
  if (!/^\d+$/.test(minStr) || domStr !== '*' || monthStr !== '*') return fallback
  const minute = Number(minStr)
  if (minute < 0 || minute > 59) return fallback

  // Hourly: `M * * * *` or `M */N * * *`
  if (dowStr === '*' && (hourStr === '*' || /^\*\/(\d+)$/.test(hourStr))) {
    const step = hourStr === '*' ? 1 : Number(hourStr.slice(2))
    if ((HOUR_INTERVALS as readonly number[]).includes(step)) {
      return { mode: 'hourly', everyHours: step, hour: 2, minute, daysOfWeek: [1], customCron: raw }
    }
  }

  // Daily: `M H * * *`
  if (dowStr === '*' && /^\d+$/.test(hourStr)) {
    const hour = Number(hourStr)
    if (hour >= 0 && hour <= 23) {
      return { mode: 'daily', everyHours: 6, hour, minute, daysOfWeek: [1], customCron: raw }
    }
  }

  // Weekly: `M H * * D[,D...]`
  if (/^\d+$/.test(hourStr) && /^[0-7](,[0-7])*$/.test(dowStr)) {
    const hour = Number(hourStr)
    if (hour >= 0 && hour <= 23) {
      const days = [...new Set(dowStr.split(',').map((d) => (Number(d) === 7 ? 0 : Number(d))))]
      return { mode: 'weekly', everyHours: 6, hour, minute, daysOfWeek: days, customCron: raw }
    }
  }

  return fallback
}

export function describeCron(cronExpr: string): string {
  const p = parseCronToPreset(cronExpr)
  switch (p.mode) {
    case 'hourly':
      return p.everyHours === 1
        ? `Every hour at :${pad2(p.minute)}`
        : `Every ${p.everyHours} hours at :${pad2(p.minute)}`
    case 'daily':
      return `Daily at ${pad2(p.hour)}:${pad2(p.minute)}`
    case 'weekly': {
      const labels = p.daysOfWeek
        .map((d) => WEEKDAYS.find((w) => w.value === d)?.short ?? String(d))
        .join(', ')
      return `Weekly (${labels}) at ${pad2(p.hour)}:${pad2(p.minute)}`
    }
    case 'custom':
      return `Cron: ${cronExpr}`
  }
}

export function defaultTimezone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone
    if (tz) return tz
  } catch {
    // ignore
  }
  return 'Asia/Jakarta'
}

export function timezoneOptions(current?: string): Array<{ value: string; label: string; description?: string }> {
  const list = [...COMMON_TIMEZONES]
  const browserTz = defaultTimezone()
  for (const candidate of [browserTz, current]) {
    if (candidate && !list.some((item) => item.value === candidate)) {
      list.unshift({ value: candidate, label: candidate, description: 'Custom / Local IANA timezone' })
    }
  }
  return list
}

export function relativeFutureTime(value?: string | null): string {
  if (!value) return '—'
  const target = new Date(value)
  if (Number.isNaN(target.getTime())) return '—'
  const diffSec = Math.round((target.getTime() - Date.now()) / 1000)
  if (diffSec <= 0) return 'due now'
  if (diffSec < 60) return 'in <1 min'
  const mins = Math.round(diffSec / 60)
  if (mins < 60) return `in ${mins}m`
  const hours = Math.floor(mins / 60)
  const remMins = mins % 60
  if (hours < 24) return remMins > 0 ? `in ${hours}h ${remMins}m` : `in ${hours}h`
  const days = Math.floor(hours / 24)
  const remHours = hours % 24
  if (days < 7) return remHours > 0 ? `in ${days}d ${remHours}h` : `in ${days}d`
  return target.toLocaleDateString(undefined, { day: '2-digit', month: 'short', year: 'numeric' })
}
