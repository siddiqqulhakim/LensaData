import { useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { Check, ChevronDown, Search, X } from 'lucide-react'
import * as SelectPrimitive from '@radix-ui/react-select'
import * as Popover from '@radix-ui/react-popover'
import { cn } from '@/lib/utils'
import { tagColorBadgeClass, tagColorDotClass } from '@/lib/badges'

// ---------------------------------------------------------------------------
// SelectMenu — custom dropdown (Radix Select)
// ---------------------------------------------------------------------------

export interface SelectOption {
  value: string
  label: string
  description?: string
  badge?: ReactNode
}

const sizeClass = (size: 'sm' | 'md' | 'default') => {
  if (size === 'sm') return 'h-8 px-2.5 text-xs'
  if (size === 'md') return 'h-10 px-3 text-sm'
  return 'h-9 px-3 text-[13px]'
}

const EMPTY_SENTINEL = '__empty__'

export function SelectMenu({
  value,
  onValueChange,
  options,
  placeholder = 'Select…',
  disabled,
  size = 'default',
  className,
  ariaLabel,
}: {
  value: string
  onValueChange: (value: string) => void
  options: SelectOption[]
  placeholder?: string
  disabled?: boolean
  size?: 'sm' | 'default' | 'md'
  className?: string
  ariaLabel?: string
}) {
  const internalValue = value === '' ? EMPTY_SENTINEL : value
  const hasExplicitWidth = /\b(?:[a-z0-9-]+:)?w-/.test(className ?? '')
  return (
    <SelectPrimitive.Root
      value={internalValue}
      onValueChange={(v) => onValueChange(v === EMPTY_SENTINEL ? '' : v)}
      disabled={disabled}
    >
      <SelectPrimitive.Trigger
        aria-label={ariaLabel}
        className={cn(
          'inline-flex items-center justify-between gap-2 rounded-lg border border-slate-200 bg-white text-left font-medium text-slate-700 transition-colors hover:border-slate-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-500/40 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:border-slate-600',
          !hasExplicitWidth && 'w-full',
          sizeClass(size),
          className,
        )}
      >
        <SelectPrimitive.Value placeholder={placeholder} className="truncate" />
        <SelectPrimitive.Icon asChild>
          <ChevronDown className="h-4 w-4 shrink-0 text-slate-400" />
        </SelectPrimitive.Icon>
      </SelectPrimitive.Trigger>
      <SelectPrimitive.Portal>
        <SelectPrimitive.Content
          position="popper"
          sideOffset={4}
          collisionPadding={8}
          className="z-50 max-h-[320px] min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-lg border border-slate-200 bg-white p-1 shadow-lg dark:border-slate-700 dark:bg-slate-900"
        >
          <SelectPrimitive.Viewport className="p-0">
            {options.length === 0 && <div className="px-2.5 py-2 text-xs text-slate-500">No options</div>}
            {options.map((opt) => (
              <SelectPrimitive.Item
                key={opt.value || EMPTY_SENTINEL}
                value={opt.value === '' ? EMPTY_SENTINEL : opt.value}
                className="relative flex cursor-pointer select-none flex-col rounded-md px-2.5 py-1.5 pr-7 text-[13px] text-slate-700 outline-none data-[highlighted]:bg-slate-100 dark:text-slate-200 dark:data-[highlighted]:bg-slate-800"
              >
                <SelectPrimitive.ItemText asChild>
                  <span className="flex items-center gap-1.5 truncate font-medium">
                    {opt.badge}
                    {opt.label}
                  </span>
                </SelectPrimitive.ItemText>
                {opt.description && <span className="truncate text-[11px] text-slate-400">{opt.description}</span>}
                <SelectPrimitive.ItemIndicator className="absolute right-2 top-1/2 -translate-y-1/2 text-emerald-600 dark:text-emerald-400">
                  <Check className="h-3.5 w-3.5" />
                </SelectPrimitive.ItemIndicator>
              </SelectPrimitive.Item>
            ))}
          </SelectPrimitive.Viewport>
        </SelectPrimitive.Content>
      </SelectPrimitive.Portal>
    </SelectPrimitive.Root>
  )
}

// ---------------------------------------------------------------------------
// SearchableCombobox — popover + search input (Owner / Steward / asset pickers)
// ---------------------------------------------------------------------------

export interface ComboboxOption {
  value: string
  label: string
  description?: string
  badge?: string
  inactive?: boolean
}

export function SearchableCombobox({
  value,
  onValueChange,
  options,
  placeholder = 'Select…',
  disabled,
  className,
  ariaLabel,
  avatar = false,
  allowClear = false,
}: {
  value: string
  onValueChange: (value: string) => void
  options: ComboboxOption[]
  placeholder?: string
  disabled?: boolean
  className?: string
  ariaLabel?: string
  avatar?: boolean
  allowClear?: boolean
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const selected = options.find((o) => o.value === value) ?? null

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return options
    return options.filter(
      (o) => o.label.toLowerCase().includes(q) || (o.description ?? '').toLowerCase().includes(q),
    )
  }, [options, query])

  useEffect(() => {
    setActive(0)
  }, [query, open])

  const pick = (v: string) => {
    onValueChange(v)
    setOpen(false)
    setQuery('')
  }

  const onKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActive((a) => Math.min(filtered.length - 1, a + 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((a) => Math.max(0, a - 1))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      const item = filtered[active]
      if (item) pick(item.value)
    } else if (e.key === 'Escape') {
      setOpen(false)
    }
  }

  return (
    <Popover.Root open={open} onOpenChange={(o) => { setOpen(o); if (!o) setQuery('') }}>
      <Popover.Trigger asChild>
        <button
          type="button"
          aria-label={ariaLabel}
          disabled={disabled}
          className={cn(
            'flex h-9 w-full items-center justify-between gap-2 rounded-lg border border-slate-200 bg-white px-3 text-left text-[13px] font-medium text-slate-700 transition-colors hover:border-slate-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-500/40 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200',
            className,
          )}
        >
          {selected ? (
            <span className="flex min-w-0 items-center gap-2">
              {avatar && (
                <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-slate-200 text-[9px] font-semibold text-slate-600 dark:bg-slate-700 dark:text-slate-300">
                  {selected.label.trim().charAt(0).toUpperCase() || '?'}
                </span>
              )}
              <span className="truncate">{selected.label}</span>
              {selected.badge && <span className="shrink-0 text-[10px] text-slate-400">({selected.badge})</span>}
            </span>
          ) : (
            <span className="truncate text-slate-400">{placeholder}</span>
          )}
          <span className="flex shrink-0 items-center gap-1">
            {allowClear && value && (
              <span
                role="button"
                tabIndex={0}
                aria-label="Clear selection"
                onClick={(e) => { e.stopPropagation(); pick('') }}
                onKeyDown={(e) => { if (e.key === 'Enter') { e.stopPropagation(); pick('') } }}
                className="rounded p-0.5 text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
              >
                <X className="h-3.5 w-3.5" />
              </span>
            )}
            <ChevronDown className="h-4 w-4 text-slate-400" />
          </span>
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          align="start"
          sideOffset={4}
          collisionPadding={8}
          onOpenAutoFocus={(e) => e.preventDefault()}
          className="z-50 w-[var(--radix-popover-trigger-width)] min-w-[240px] overflow-hidden rounded-lg border border-slate-200 bg-white shadow-lg dark:border-slate-700 dark:bg-slate-900"
        >
          <div className="border-b border-slate-100 p-2 dark:border-slate-800">
            <div className="relative">
              <Search className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                autoFocus
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onKeyDown={onKeyDown}
                placeholder="Search…"
                aria-label={`Search ${ariaLabel ?? 'options'}`}
                className="h-8 w-full rounded-md border border-slate-200 bg-white pl-8 pr-2 text-xs text-slate-700 outline-none focus:border-emerald-400 focus:ring-2 focus:ring-emerald-500/20 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              />
            </div>
          </div>
          <div className="max-h-64 overflow-y-auto p-1">
            {filtered.length === 0 && <div className="px-2.5 py-3 text-xs text-slate-500">No results</div>}
            {filtered.map((opt, idx) => (
              <button
                key={opt.value || '__empty__'}
                type="button"
                onMouseEnter={() => setActive(idx)}
                onClick={() => pick(opt.value)}
                className={cn(
                  'flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-[13px]',
                  idx === active ? 'bg-slate-100 dark:bg-slate-800' : '',
                )}
              >
                <span className="flex min-w-0 items-center gap-2">
                  {avatar && opt.value !== '' && (
                    <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-slate-200 text-[9px] font-semibold text-slate-600 dark:bg-slate-700 dark:text-slate-300">
                      {opt.label.trim().charAt(0).toUpperCase() || '?'}
                    </span>
                  )}
                  <span className="min-w-0">
                    <span className="block truncate font-medium text-slate-700 dark:text-slate-200">{opt.label}</span>
                    {opt.description && <span className="block truncate text-[11px] text-slate-400">{opt.description}</span>}
                  </span>
                </span>
                {opt.badge && <span className="shrink-0 text-[10px] text-slate-400">({opt.badge})</span>}
                {value === opt.value && <Check className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />}
              </button>
            ))}
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}

// ---------------------------------------------------------------------------
// Chips
// ---------------------------------------------------------------------------

export function TagChip({
  tag,
  onRemove,
  title,
  className,
  linkTo,
}: {
  tag: { name: string; fqn: string; group_name?: string; group_slug?: string; color_key?: string; source?: string; description?: string }
  onRemove?: () => void
  title?: string
  className?: string
  /** When set, the chip label links to this destination (e.g. /explore?tag=fqn). */
  linkTo?: string
}) {
  const label = tag.name
  const content = (
    <>
      <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', tagColorDotClass(tag.color_key))} />
      {linkTo ? <Link to={linkTo} onClick={(e) => e.stopPropagation()} className="hover:underline">{label}</Link> : label}
    </>
  )
  return (
    <span
      title={title ?? `${tag.group_name}${tag.description ? ': ' + tag.description : ''} (${tag.fqn})`}
      className={cn(
        'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium',
        tagColorBadgeClass(tag.color_key),
        className,
      )}
    >
      {content}
      {tag.source === 'propagated' && <span className="text-[9px] opacity-70">↗</span>}
      {onRemove && (
        <button
          type="button"
          aria-label={`Remove tag ${tag.name}`}
          onClick={(e) => { e.preventDefault(); e.stopPropagation(); onRemove() }}
          className="ml-0.5 rounded-full p-0.5 opacity-60 hover:opacity-100"
        >
          <X className="h-2.5 w-2.5" />
        </button>
      )}
    </span>
  )
}

export function GlossaryChip({
  term,
  onRemove,
}: {
  term: { term_id: string; name: string; link_id?: string }
  onRemove?: () => void
}) {
  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-2 py-0.5 text-[11px] font-medium text-indigo-700 dark:border-indigo-800 dark:bg-indigo-950/40 dark:text-indigo-300">
      <Link to={`/glossary/${term.term_id}`} onClick={(e) => e.stopPropagation()} className="hover:underline">
        {term.name}
      </Link>
      {onRemove && (
        <button
          type="button"
          aria-label={`Unlink glossary term ${term.name}`}
          onClick={(e) => { e.preventDefault(); e.stopPropagation(); onRemove() }}
          className="ml-0.5 rounded-full p-0.5 opacity-60 hover:opacity-100"
        >
          <X className="h-2.5 w-2.5" />
        </button>
      )}
    </span>
  )
}

// ---------------------------------------------------------------------------
// MultiTagPicker — grouped tag picker popover
// ---------------------------------------------------------------------------

export interface TagGroupWithTags {
  id: string
  slug: string
  name: string
  description?: string
  mutually_exclusive: boolean
  is_system?: boolean
  tags?: Array<{
    id: string
    fqn: string
    slug: string
    name: string
    description?: string
    color_key?: string
    source?: string
  }>
}

export function MultiTagPicker({
  groups,
  assignedFqns,
  onToggle,
  onAssign,
  trigger,
  canManage = false,
  className,
  align = 'start',
}: {
  groups: TagGroupWithTags[]
  assignedFqns: Set<string>
  onToggle?: (tag: { id: string; fqn: string; group_slug: string; group_id: string; mutually_exclusive: boolean }) => void
  onAssign: (tag: { id: string; fqn: string; group_slug: string; group_id: string; mutually_exclusive: boolean }) => void
  trigger?: ReactNode
  canManage?: boolean
  className?: string
  align?: 'start' | 'end'
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')

  const filteredGroups = useMemo(() => {
    const q = query.trim().toLowerCase()
    return groups
      .map((g) => ({
        ...g,
        tags: (g.tags ?? []).filter(
          (t) => !q || t.name.toLowerCase().includes(q) || t.fqn.toLowerCase().includes(q) || g.name.toLowerCase().includes(q),
        ),
      }))
      .filter((g) => g.tags.length > 0)
  }, [groups, query])

  return (
    <Popover.Root open={open} onOpenChange={(o) => { setOpen(o); if (!o) setQuery('') }}>
      <Popover.Trigger asChild>
        {trigger ?? (
          <button
            type="button"
            className={cn(
              'inline-flex h-6 items-center gap-1 rounded-full border border-dashed border-slate-300 px-2 text-[10px] font-medium text-slate-500 hover:border-emerald-400 hover:text-emerald-700 dark:border-slate-700 dark:text-slate-400',
              className,
            )}
          >
            + Tag
          </button>
        )}
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          align={align}
          sideOffset={4}
          collisionPadding={8}
          onOpenAutoFocus={(e) => e.preventDefault()}
          className="z-50 w-[300px] overflow-hidden rounded-lg border border-slate-200 bg-white shadow-xl dark:border-slate-700 dark:bg-slate-900"
        >
          <div className="border-b border-slate-100 p-2 dark:border-slate-800">
            <div className="relative">
              <Search className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                autoFocus
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Search tags…"
                aria-label="Search tags"
                className="h-8 w-full rounded-md border border-slate-200 bg-white pl-8 pr-2 text-xs text-slate-700 outline-none focus:border-emerald-400 focus:ring-2 focus:ring-emerald-500/20 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              />
            </div>
          </div>
          <div className="max-h-[320px] overflow-y-auto p-2">
            {filteredGroups.length === 0 && <div className="px-2 py-3 text-xs text-slate-500">No results</div>}
            {filteredGroups.map((g) => (
              <div key={g.id} className="mb-2 last:mb-0">
                <div className="mb-1 flex items-center gap-1.5 px-1">
                  <span className="text-[10px] font-semibold uppercase tracking-wide text-slate-400">{g.name}</span>
                  {g.mutually_exclusive && (
                    <span className="rounded-full bg-slate-100 px-1.5 py-0 text-[9px] font-medium text-slate-500 dark:bg-slate-800 dark:text-slate-400">
                      Exclusive
                    </span>
                  )}
                </div>
                <div className="space-y-0.5">
                  {g.tags.map((t) => {
                    const active = assignedFqns.has(t.fqn)
                    const payload = { id: t.id, fqn: t.fqn, group_slug: g.slug, group_id: g.id, mutually_exclusive: g.mutually_exclusive }
                    return (
                      <div
                        key={t.id}
                        role="button"
                        tabIndex={0}
                        onClick={() => (active ? (onToggle ?? onAssign)(payload) : onAssign(payload))}
                        onKeyDown={(e) => { if (e.key === 'Enter') { const fn = active ? (onToggle ?? onAssign) : onAssign; fn(payload) } }}
                        className={cn(
                          'flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] transition-colors',
                          active ? 'bg-emerald-50 dark:bg-emerald-950/30' : 'hover:bg-slate-50 dark:hover:bg-slate-800',
                        )}
                      >
                        <span className="flex min-w-0 items-center gap-1.5">
                          <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', tagColorDotClass(t.color_key))} />
                          <span className="truncate font-medium text-slate-700 dark:text-slate-200">{t.name}</span>
                          <span className="truncate font-mono text-[10px] text-slate-400">{t.fqn}</span>
                        </span>
                        {active && <Check className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />}
                      </div>
                    )
                  })}
                </div>
              </div>
            ))}
          </div>
          {canManage && (
            <div className="border-t border-slate-100 px-3 py-2 dark:border-slate-800">
              <Link to="/tags" onClick={() => setOpen(false)} className="text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400">
                Manage tags →
              </Link>
            </div>
          )}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}

// ---------------------------------------------------------------------------
// GlossaryTermPicker — popover search over glossary terms
// ---------------------------------------------------------------------------

export interface GlossaryPickerTerm {
  id: string
  name: string
  status: string
  slug?: string
}

export function GlossaryTermPicker({
  terms,
  linkedIds,
  onPick,
  onUnpick,
  trigger,
  align = 'start',
  className,
}: {
  terms: GlossaryPickerTerm[]
  linkedIds: Set<string>
  onPick: (termId: string) => void
  onUnpick?: (termId: string) => void
  trigger?: ReactNode
  align?: 'start' | 'end'
  className?: string
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const inputRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    if (open) window.setTimeout(() => inputRef.current?.focus(), 30)
  }, [open])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return terms
    return terms.filter((t) => t.name.toLowerCase().includes(q) || (t.slug ?? '').toLowerCase().includes(q))
  }, [terms, query])

  const toggle = (t: GlossaryPickerTerm) => {
    const linked = linkedIds.has(t.id)
    if (linked) onUnpick?.(t.id)
    else onPick(t.id)
  }

  return (
    <Popover.Root open={open} onOpenChange={(o) => { setOpen(o); if (!o) setQuery('') }}>
      <Popover.Trigger asChild>
        {trigger ?? (
          <button
            type="button"
            className={cn(
              'inline-flex h-6 items-center gap-1 rounded-full border border-dashed border-indigo-300 px-2 text-[10px] font-medium text-indigo-600 hover:border-indigo-400 hover:bg-indigo-50 dark:border-indigo-700 dark:text-indigo-300 dark:hover:bg-indigo-950/40',
              className,
            )}
          >
            + Term
          </button>
        )}
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          align={align}
          sideOffset={4}
          collisionPadding={8}
          onOpenAutoFocus={(e) => e.preventDefault()}
          className="z-50 w-[280px] overflow-hidden rounded-lg border border-slate-200 bg-white shadow-xl dark:border-slate-700 dark:bg-slate-900"
        >
          <div className="border-b border-slate-100 p-2 dark:border-slate-800">
            <div className="relative">
              <Search className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                ref={inputRef}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Search glossary terms…"
                aria-label="Search glossary terms"
                className="h-8 w-full rounded-md border border-slate-200 bg-white pl-8 pr-2 text-xs text-slate-700 outline-none focus:border-indigo-400 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
              />
            </div>
          </div>
          <div className="max-h-64 overflow-y-auto p-1">
            {filtered.length === 0 && <div className="px-2.5 py-3 text-xs text-slate-500">No results</div>}
            {filtered.map((t) => {
              const linked = linkedIds.has(t.id)
              return (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => toggle(t)}
                  className={cn(
                    'flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-[12px]',
                    linked ? 'bg-indigo-50 dark:bg-indigo-950/30' : 'hover:bg-slate-50 dark:hover:bg-slate-800',
                  )}
                >
                  <span className="truncate font-medium text-slate-700 dark:text-slate-200">{t.name}</span>
                  <span className="flex shrink-0 items-center gap-1">
                    <span className="text-[10px] text-slate-400">{t.status}</span>
                    {linked && <Check className="h-3.5 w-3.5 text-indigo-600 dark:text-indigo-300" />}
                  </span>
                </button>
              )
            })}
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}