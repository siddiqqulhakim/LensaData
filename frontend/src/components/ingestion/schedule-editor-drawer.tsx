import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { AlertCircle, CalendarClock, Clock, X } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { IngestionSchedule, Service } from '@/api/client'
import { Badge, Button, Input } from '@/components/ui'
import { SearchableCombobox, SelectMenu } from '@/components/ui/pickers'
import { Field, SectionCard, ToggleRow } from '@/components/ingestion/service-editor/form-primitives'
import {
  buildCronFromPreset,
  defaultTimezone,
  describeCron,
  HOUR_INTERVALS,
  pad2,
  parseCronToPreset,
  timezoneOptions,
  WEEKDAYS,
  type SchedulePresetMode,
  type SchedulePresetState,
} from '@/components/ingestion/schedule-helpers'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { useToast } from '@/hooks/use-toast'

const HOUR_OPTIONS = Array.from({ length: 24 }, (_, h) => ({ value: String(h), label: `${pad2(h)}:00` }))
const MINUTE_OPTIONS = Array.from({ length: 60 }, (_, m) => ({ value: String(m), label: `:${pad2(m)}` }))
const INTERVAL_MINUTE_OPTIONS = [0, 5, 10, 15, 20, 30, 45].map((m) => ({ value: String(m), label: `:${pad2(m)}` }))

export function ScheduleEditorDrawer({
  open,
  editing,
  defaultServiceId,
  services,
  onClose,
  onSaved,
}: {
  open: boolean
  editing: IngestionSchedule | null
  defaultServiceId?: string | null
  services: Service[]
  onClose: () => void
  onSaved: () => void
}) {
  const toast = useToast()
  const schedulableServices = useMemo(
    () => services.filter((s) => s.platform === 'snowflake' || s.platform === 'powerbi'),
    [services],
  )

  const [serviceId, setServiceId] = useState('')
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [timezone, setTimezone] = useState(defaultTimezone())
  const [isEnabled, setIsEnabled] = useState(true)
  const [preset, setPreset] = useState<SchedulePresetState>({
    mode: 'daily',
    everyHours: 6,
    hour: 2,
    minute: 0,
    daysOfWeek: [1],
    customCron: '0 2 * * *',
  })

  useEffect(() => {
    if (!open) return
    if (editing) {
      setServiceId(editing.service_id)
      setName(editing.name)
      setDescription(editing.description)
      setTimezone(editing.timezone || defaultTimezone())
      setIsEnabled(editing.is_enabled)
      setPreset(parseCronToPreset(editing.cron_expr))
    } else {
      const initialSvcId =
        defaultServiceId && schedulableServices.some((s) => s.id === defaultServiceId)
          ? defaultServiceId
          : (schedulableServices[0]?.id ?? '')
      setServiceId(initialSvcId)
      setName('')
      setDescription('')
      setTimezone(defaultTimezone())
      setIsEnabled(true)
      setPreset({
        mode: 'daily',
        everyHours: 6,
        hour: 2,
        minute: 0,
        daysOfWeek: [1],
        customCron: '0 2 * * *',
      })
    }
  }, [open, editing, defaultServiceId, schedulableServices])

  const cronExpr = useMemo(() => buildCronFromPreset(preset), [preset])
  const debouncedCron = useDebouncedValue(cronExpr, 250)
  const debouncedTz = useDebouncedValue(timezone, 250)

  const preview = useQuery({
    queryKey: ['ingestion-schedule-preview', debouncedCron, debouncedTz],
    queryFn: () =>
      api.ingestionSchedulePreview({
        cron_expr: debouncedCron,
        timezone: debouncedTz,
        count: 5,
      }),
    enabled: open && debouncedCron.trim().length > 0,
    retry: false,
    staleTime: 10_000,
  })

  const serviceOptions = useMemo(
    () =>
      schedulableServices.map((s) => ({
        value: s.id,
        label: s.display_name,
        description: s.name,
        badge: s.is_enabled ? s.platform : 'disabled',
      })),
    [schedulableServices],
  )

  const tzOptions = useMemo(() => timezoneOptions(timezone), [timezone])

  const save = useMutation({
    mutationFn: async () => {
      if (editing) {
        return api.ingestionSchedulePatch(editing.id, {
          name: name.trim(),
          description: description.trim(),
          cron_expr: cronExpr,
          timezone,
          is_enabled: isEnabled,
        })
      }
      return api.ingestionScheduleCreate({
        service_id: serviceId,
        name: name.trim(),
        description: description.trim(),
        cron_expr: cronExpr,
        timezone,
        is_enabled: isEnabled,
      })
    },
    onSuccess: (saved) => {
      toast.success(editing ? `Schedule "${saved.name}" updated` : `Schedule "${saved.name}" created`)
      onSaved()
      onClose()
    },
    onError: (err) => toast.error(err instanceof ApiError ? `${err.status} ${err.message}` : String(err)),
  })

  const switchMode = (mode: SchedulePresetMode) => {
    setPreset((prev) => {
      const currentCron = buildCronFromPreset(prev)
      if (mode === 'custom') {
        return { ...prev, mode, customCron: currentCron }
      }
      return { ...prev, mode }
    })
  }

  const toggleWeekday = (day: number) => {
    setPreset((prev) => {
      const exists = prev.daysOfWeek.includes(day)
      const next = exists ? prev.daysOfWeek.filter((d) => d !== day) : [...prev.daysOfWeek, day]
      if (next.length === 0) return prev
      return { ...prev, daysOfWeek: next.sort((a, b) => a - b) }
    })
  }

  if (!open) return null

  const previewError =
    preview.isError && preview.error instanceof ApiError
      ? preview.error.message
      : preview.isError
        ? 'Invalid cron expression or timezone'
        : null
  const canSubmit =
    !save.isPending &&
    Boolean(serviceId) &&
    name.trim().length > 0 &&
    cronExpr.trim().length > 0 &&
    !previewError

  return (
    <div className="fixed inset-0 z-50 flex justify-end bg-black/40" onClick={onClose}>
      <div
        className="flex h-full w-full max-w-2xl flex-col border-l border-slate-200 bg-white shadow-2xl dark:border-slate-800 dark:bg-slate-950"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 border-b border-slate-200 px-6 py-4 dark:border-slate-800">
          <div className="min-w-0">
            <h2 className="flex items-center gap-2 truncate text-base font-semibold">
              <CalendarClock className="h-4 w-4 text-emerald-600" />
              {editing ? `Edit Schedule — ${editing.name}` : 'Add Ingestion Schedule'}
            </h2>
            <p className="mt-0.5 text-xs text-slate-500">
              Automatically trigger recurring Snowflake or Power BI ingestion runs with single-flight overlap protection.
            </p>
          </div>
          <Button variant="ghost" size="icon" onClick={onClose} aria-label="Close">
            <X className="h-4 w-4" />
          </Button>
        </div>

        {/* Body */}
        <div className="flex-1 space-y-4 overflow-y-auto px-6 py-5">
          <SectionCard title="Target & Identity" description="Choose the connector service and name this schedule.">
            <div className="space-y-3">
              <Field label="Service" hint={editing ? 'Target service cannot be changed after creation.' : 'Scheduled runs use this service’s saved configuration and encrypted credentials.'}>
                <SearchableCombobox
                  value={serviceId}
                  onValueChange={setServiceId}
                  options={serviceOptions}
                  placeholder={schedulableServices.length === 0 ? 'No Snowflake or Power BI services configured' : 'Select service…'}
                  ariaLabel="Target service"
                  disabled={Boolean(editing) || schedulableServices.length === 0}
                />
              </Field>
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Schedule Name">
                  <Input
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Daily Nightly Sync"
                  />
                </Field>
                <Field label="Description (optional)">
                  <Input
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="Metadata + lineage refresh"
                  />
                </Field>
              </div>
            </div>
          </SectionCard>

          <SectionCard title="Cadence & Timezone" description="Pick a preset or enter a standard 5-field cron expression.">
            <div className="space-y-4">
              {/* Mode selector */}
              <div className="grid grid-cols-4 gap-1.5 rounded-lg border border-slate-200 bg-slate-50 p-1 dark:border-slate-800 dark:bg-slate-900">
                {(
                  [
                    { id: 'hourly', label: 'Hourly' },
                    { id: 'daily', label: 'Daily' },
                    { id: 'weekly', label: 'Weekly' },
                    { id: 'custom', label: 'Custom Cron' },
                  ] as const
                ).map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => switchMode(item.id)}
                    className={`rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors ${
                      preset.mode === item.id
                        ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100'
                        : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-300'
                    }`}
                  >
                    {item.label}
                  </button>
                ))}
              </div>

              {preset.mode === 'hourly' && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="Interval">
                    <SelectMenu
                      value={String(preset.everyHours)}
                      onValueChange={(v) => setPreset((p) => ({ ...p, everyHours: Number(v) }))}
                      options={HOUR_INTERVALS.map((h) => ({
                        value: String(h),
                        label: h === 1 ? 'Every 1 hour' : `Every ${h} hours`,
                      }))}
                    />
                  </Field>
                  <Field label="At Minute">
                    <SelectMenu
                      value={String(preset.minute)}
                      onValueChange={(v) => setPreset((p) => ({ ...p, minute: Number(v) }))}
                      options={INTERVAL_MINUTE_OPTIONS}
                    />
                  </Field>
                </div>
              )}

              {preset.mode === 'daily' && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="Hour (00–23)">
                    <SelectMenu
                      value={String(preset.hour)}
                      onValueChange={(v) => setPreset((p) => ({ ...p, hour: Number(v) }))}
                      options={HOUR_OPTIONS}
                    />
                  </Field>
                  <Field label="Minute (00–59)">
                    <SelectMenu
                      value={String(preset.minute)}
                      onValueChange={(v) => setPreset((p) => ({ ...p, minute: Number(v) }))}
                      options={MINUTE_OPTIONS}
                    />
                  </Field>
                </div>
              )}

              {preset.mode === 'weekly' && (
                <div className="space-y-3">
                  <Field label="Days of Week">
                    <div className="flex flex-wrap gap-1.5">
                      {WEEKDAYS.map((d) => {
                        const selected = preset.daysOfWeek.includes(d.value)
                        return (
                          <button
                            key={d.value}
                            type="button"
                            onClick={() => toggleWeekday(d.value)}
                            className={`rounded-md border px-3 py-1.5 text-xs font-medium transition-colors ${
                              selected
                                ? 'border-emerald-500 bg-emerald-50 text-emerald-700 dark:border-emerald-600 dark:bg-emerald-950/50 dark:text-emerald-300'
                                : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300'
                            }`}
                          >
                            {d.short}
                          </button>
                        )
                      })}
                    </div>
                  </Field>
                  <div className="grid gap-3 sm:grid-cols-2">
                    <Field label="Hour (00–23)">
                      <SelectMenu
                        value={String(preset.hour)}
                        onValueChange={(v) => setPreset((p) => ({ ...p, hour: Number(v) }))}
                        options={HOUR_OPTIONS}
                      />
                    </Field>
                    <Field label="Minute (00–59)">
                      <SelectMenu
                        value={String(preset.minute)}
                        onValueChange={(v) => setPreset((p) => ({ ...p, minute: Number(v) }))}
                        options={MINUTE_OPTIONS}
                      />
                    </Field>
                  </div>
                </div>
              )}

              {preset.mode === 'custom' && (
                <Field
                  label="Cron Expression (5 fields)"
                  hint="Format: minute hour day-of-month month day-of-week (e.g. 0 */6 * * * or 30 2 * * MON-FRI)"
                >
                  <Input
                    value={preset.customCron}
                    onChange={(e) => setPreset((p) => ({ ...p, customCron: e.target.value }))}
                    placeholder="0 2 * * *"
                    className="font-mono text-xs"
                  />
                </Field>
              )}

              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Timezone (IANA)">
                  <SearchableCombobox
                    value={timezone}
                    onValueChange={setTimezone}
                    options={tzOptions}
                    placeholder="Select timezone…"
                    ariaLabel="Schedule timezone"
                  />
                </Field>
                <Field label="Effective Cron">
                  <div className="flex h-10 items-center justify-between gap-2 rounded-md border border-slate-200 bg-slate-50 px-3 text-xs dark:border-slate-800 dark:bg-slate-900">
                    <code className="font-mono font-medium text-slate-800 dark:text-slate-100">{cronExpr || '—'}</code>
                    <Badge variant="outline" className="shrink-0 !text-[10px]">
                      {describeCron(cronExpr)}
                    </Badge>
                  </div>
                </Field>
              </div>

              {/* Next runs preview */}
              <div className="rounded-lg border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-slate-900/50">
                <div className="mb-2 flex items-center justify-between text-xs font-medium text-slate-700 dark:text-slate-200">
                  <span className="inline-flex items-center gap-1.5">
                    <Clock className="h-3.5 w-3.5 text-emerald-600" />
                    Upcoming Runs Preview ({timezone})
                  </span>
                  {preview.isFetching && <span className="text-[11px] text-slate-400">Calculating…</span>}
                </div>
                {previewError ? (
                  <div className="flex items-start gap-2 rounded-md border border-rose-200 bg-rose-50 px-2.5 py-2 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
                    <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                    <span>{previewError}</span>
                  </div>
                ) : preview.data?.next_runs_local && preview.data.next_runs_local.length > 0 ? (
                  <ol className="space-y-1 text-xs text-slate-600 dark:text-slate-300">
                    {preview.data.next_runs_local.map((ts, i) => (
                      <li key={preview.data.next_runs[i] ?? ts} className="flex items-center gap-2 font-mono text-[11px]">
                        <span className="inline-flex h-4 w-4 items-center justify-center rounded-full bg-emerald-100 text-[10px] font-semibold text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300">
                          {i + 1}
                        </span>
                        <span>{ts}</span>
                      </li>
                    ))}
                  </ol>
                ) : (
                  <p className="text-xs text-slate-400">Enter a valid schedule to preview upcoming run times.</p>
                )}
              </div>
            </div>
          </SectionCard>

          <SectionCard title="Activation" description="Paused schedules remain saved but do not enqueue automatic runs.">
            <ToggleRow
              label="Schedule enabled"
              description="Automatically enqueue ingestion runs at each scheduled occurrence."
              checked={isEnabled}
              onChange={setIsEnabled}
            />
          </SectionCard>
        </div>

        {/* Footer */}
        <div className="flex items-center justify-end gap-2 border-t border-slate-200 px-6 py-3.5 dark:border-slate-800">
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="button" disabled={!canSubmit} onClick={() => save.mutate()}>
            {save.isPending ? 'Saving…' : editing ? 'Save Changes' : 'Create Schedule'}
          </Button>
        </div>
      </div>
    </div>
  )
}

export default ScheduleEditorDrawer
