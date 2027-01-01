import { useEffect, useMemo, useRef, useState } from 'react'
import {
  BarChart3,
  BookOpen,
  Check,
  ChevronDown,
  ChevronRight,
  Columns3,
  Database,
  FolderKanban,
  Globe,
  Lock,
  Minus,
  Package,
  Search,
  Shield,
  ShieldCheck,
  SlidersHorizontal,
  Tag,
  User,
  X,
} from 'lucide-react'
import type { CatalogFacetBucket, CatalogFacetsResponse } from '@/api/client'
import { PlatformIcon } from '@/components/platform-icon'
import { platformLabel } from '@/lib/platforms'
import { tagColorDotClass } from '@/lib/badges'
import {
  CHART_SUBTYPES,
  CHART_TYPE_VALUES,
  DATASET_SUBTYPES,
  DATASET_TYPE_VALUES,
  certificationDisplayLabel,
  databaseFacetTitle,
  isGroupFullySelected,
  isGroupPartiallySelected,
  isPowerbiOnlySelection,
  policyKindLabel,
  tierDisplayLabel,
  typeFilterSummaryLabel,
  type ExploreEntityMode,
  type ExploreFilterState,
} from './explore-helpers'

interface TopFilterBarProps {
  facets?: CatalogFacetsResponse
  state: ExploreFilterState
  onSelectEntity: (entity: ExploreEntityMode) => void
  onSetAssetTypes: (types: string[]) => void
  onToggleAssetType: (type: string) => void
  onToggleGroupTypes: (groupTypes: string[]) => void
  onToggleMulti: (key: string, value: string) => void
  onClearKey: (key: string) => void
  onToggleBool: (key: string, next: boolean) => void
}

function useDropdownOutsideClose(open: boolean, onClose: () => void) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const handleClick = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const handleKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    document.addEventListener('mousedown', handleClick)
    document.addEventListener('keydown', handleKey)
    return () => {
      document.removeEventListener('mousedown', handleClick)
      document.removeEventListener('keydown', handleKey)
    }
  }, [open, onClose])
  return ref
}

interface FilterPillButtonProps {
  icon: React.ReactNode
  label: string
  activeCount?: number
  active?: boolean
  open: boolean
  onToggle: () => void
  onClear?: () => void
}

function FilterPillButton({
  icon,
  label,
  activeCount = 0,
  active = false,
  open,
  onToggle,
  onClear,
}: FilterPillButtonProps) {
  const isActive = active || activeCount > 0
  return (
    <div
      className={`inline-flex items-center rounded-lg border text-xs font-medium transition-colors ${
        isActive
          ? 'border-emerald-300 bg-emerald-50 text-emerald-800 dark:border-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
          : open
            ? 'border-slate-300 bg-slate-50 text-slate-900 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-100'
            : 'border-slate-200 bg-white text-slate-700 hover:border-slate-300 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800'
      }`}
    >
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        className="inline-flex items-center gap-1.5 px-2.5 py-1.5"
      >
        <span className="opacity-80">{icon}</span>
        <span>{label}</span>
        {activeCount > 0 && (
          <span className="rounded-full bg-emerald-600 px-1.5 py-0 text-[10px] font-semibold text-white tabular-nums">
            {activeCount}
          </span>
        )}
        <ChevronDown className={`h-3 w-3 opacity-60 transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
      {isActive && onClear && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation()
            onClear()
          }}
          aria-label={`Clear ${label}`}
          className="mr-1 rounded p-0.5 text-emerald-700/70 hover:bg-emerald-100 hover:text-emerald-900 dark:text-emerald-300/70 dark:hover:bg-emerald-900/50"
        >
          <X className="h-3 w-3" />
        </button>
      )}
    </div>
  )
}

interface MultiSelectDropdownProps {
  id: string
  icon: React.ReactNode
  label: string
  buckets: CatalogFacetBucket[]
  selected: string[]
  openId: string | null
  setOpenId: (id: string | null) => void
  onToggle: (value: string) => void
  onClear: () => void
  formatLabel?: (bucket: CatalogFacetBucket) => string
  renderIcon?: (bucket: CatalogFacetBucket) => React.ReactNode
  searchable?: boolean
  emptyText?: string
}

function MultiSelectDropdown({
  id,
  icon,
  label,
  buckets,
  selected,
  openId,
  setOpenId,
  onToggle,
  onClear,
  formatLabel,
  renderIcon,
  searchable = true,
  emptyText = 'No options available',
}: MultiSelectDropdownProps) {
  const open = openId === id
  const [search, setSearch] = useState('')
  const ref = useDropdownOutsideClose(open, () => {
    setOpenId(null)
    setSearch('')
  })
  const selectedSet = useMemo(() => new Set(selected.map((v) => v.toLowerCase())), [selected])

  const filtered = useMemo(() => {
    const term = search.trim().toLowerCase()
    if (!term) return buckets
    return buckets.filter((b) => {
      const lbl = (formatLabel ? formatLabel(b) : b.label || b.value).toLowerCase()
      return lbl.includes(term) || b.value.toLowerCase().includes(term)
    })
  }, [buckets, search, formatLabel])

  return (
    <div ref={ref} className="relative">
      <FilterPillButton
        icon={icon}
        label={label}
        activeCount={selected.length}
        open={open}
        onToggle={() => setOpenId(open ? null : id)}
        onClear={selected.length > 0 ? onClear : undefined}
      />

      {open && (
        <div className="absolute left-0 top-full z-40 mt-1.5 w-64 rounded-xl border border-slate-200 bg-white p-2 shadow-lg dark:border-slate-700 dark:bg-slate-900">
          {searchable && buckets.length > 5 && (
            <div className="relative mb-2">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                type="text"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={`Search ${label.toLowerCase()}…`}
                autoFocus
                className="h-8 w-full rounded-lg border border-slate-200 bg-slate-50 pl-8 pr-2.5 text-xs outline-none focus:border-emerald-400 focus:bg-white dark:border-slate-700 dark:bg-slate-800 dark:focus:bg-slate-900"
              />
            </div>
          )}

          <div className="max-h-60 space-y-0.5 overflow-y-auto">
            {filtered.length === 0 && (
              <p className="px-2 py-4 text-center text-xs text-slate-400">{emptyText}</p>
            )}
            {filtered.map((bucket) => {
              const checked = selectedSet.has(bucket.value.toLowerCase())
              const display = formatLabel ? formatLabel(bucket) : bucket.label || bucket.value
              return (
                <button
                  key={bucket.value}
                  type="button"
                  onClick={() => onToggle(bucket.value)}
                  className={`flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-xs transition-colors ${
                    checked
                      ? 'bg-emerald-50 font-medium text-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300'
                      : 'text-slate-700 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800/70'
                  }`}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <span
                      className={`flex h-4 w-4 shrink-0 items-center justify-center rounded border ${
                        checked
                          ? 'border-emerald-600 bg-emerald-600 text-white'
                          : 'border-slate-300 bg-white dark:border-slate-600 dark:bg-slate-900'
                      }`}
                    >
                      {checked && <Check className="h-3 w-3" />}
                    </span>
                    {renderIcon?.(bucket)}
                    <span className="truncate" title={display}>
                      {display}
                    </span>
                  </span>
                  <span className="shrink-0 text-[11px] tabular-nums text-slate-400">{bucket.count}</span>
                </button>
              )
            })}
          </div>

          {selected.length > 0 && (
            <div className="mt-2 flex justify-end border-t border-slate-100 pt-1.5 dark:border-slate-800">
              <button
                type="button"
                onClick={onClear}
                className="text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
              >
                Clear {label.toLowerCase()}
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

export function ExploreTopFilterBar({
  facets,
  state,
  onSelectEntity,
  onSetAssetTypes,
  onToggleAssetType,
  onToggleGroupTypes,
  onToggleMulti,
  onClearKey,
  onToggleBool,
}: TopFilterBarProps) {
  const [openId, setOpenId] = useState<string | null>(null)
  const [datasetsExpanded, setDatasetsExpanded] = useState(true)
  const [chartsExpanded, setChartsExpanded] = useState(true)

  const typeRef = useDropdownOutsideClose(openId === 'type', () => setOpenId(null))
  const moreRef = useDropdownOutsideClose(openId === 'more', () => setOpenId(null))

  const assetTypeCountMap = useMemo(() => {
    const map = new Map<string, number>()
    for (const b of facets?.asset_types ?? []) {
      map.set(b.value.toLowerCase(), b.count)
    }
    return map
  }, [facets?.asset_types])

  const datasetTotal = DATASET_TYPE_VALUES.reduce((acc, k) => acc + (assetTypeCountMap.get(k) ?? 0), 0)
  const chartTotal = CHART_TYPE_VALUES.reduce((acc, k) => acc + (assetTypeCountMap.get(k) ?? 0), 0)

  const datasetsFull = state.entity === 'assets' && isGroupFullySelected(state.assetTypes, DATASET_TYPE_VALUES)
  const datasetsPartial = state.entity === 'assets' && isGroupPartiallySelected(state.assetTypes, DATASET_TYPE_VALUES)
  const chartsFull = state.entity === 'assets' && isGroupFullySelected(state.assetTypes, CHART_TYPE_VALUES)
  const chartsPartial = state.entity === 'assets' && isGroupPartiallySelected(state.assetTypes, CHART_TYPE_VALUES)

  const selectedTypesSet = new Set(state.assetTypes.map((t) => t.toLowerCase()))
  const typeActive = state.entity !== 'assets' || state.assetTypes.length > 0
  const typeLabel = typeFilterSummaryLabel(state.entity, state.assetTypes)

  const availablePlatforms = useMemo(
    () => (facets?.platforms ?? []).map((p) => p.value),
    [facets?.platforms],
  )
  const dbTitle = databaseFacetTitle(state.platforms, availablePlatforms)
  const hideSchema = isPowerbiOnlySelection(state.platforms)

  const moreActiveCount =
    state.databases.length +
    state.schemas.length +
    state.tiers.length +
    state.policyKinds.length +
    (state.pii ? 1 : 0) +
    (state.hasPolicy ? 1 : 0) +
    (state.isSecure ? 1 : 0)

  const entityItems: Array<{ mode: ExploreEntityMode; label: string; icon: React.ReactNode }> = [
    { mode: 'columns', label: 'Columns', icon: <Columns3 className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" /> },
    { mode: 'glossary', label: 'Glossary Terms', icon: <BookOpen className="h-3.5 w-3.5 text-violet-600 dark:text-violet-400" /> },
    { mode: 'tags', label: 'Tags', icon: <Tag className="h-3.5 w-3.5 text-amber-600 dark:text-amber-400" /> },
    { mode: 'domains', label: 'Domains', icon: <Globe className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" /> },
  ]

  return (
    <div className="flex flex-wrap items-center gap-2" role="toolbar" aria-label="Explore filters">
      {/* 1. Type of Asset (Hierarchical: Datasets w/ sub-types, Charts w/ sub-types, Columns, Glossary Terms, Tags, Domains) */}
      <div ref={typeRef} className="relative">
        <FilterPillButton
          icon={<FolderKanban className="h-3.5 w-3.5" />}
          label={typeLabel}
          active={typeActive}
          activeCount={state.entity === 'assets' && state.assetTypes.length > 1 && !datasetsFull && !chartsFull ? state.assetTypes.length : 0}
          open={openId === 'type'}
          onToggle={() => setOpenId(openId === 'type' ? null : 'type')}
          onClear={
            typeActive
              ? () => {
                  onSelectEntity('assets')
                  onSetAssetTypes([])
                }
              : undefined
          }
        />

        {openId === 'type' && (
          <div className="absolute left-0 top-full z-40 mt-1.5 w-72 rounded-xl border border-slate-200 bg-white p-2 shadow-lg dark:border-slate-700 dark:bg-slate-900">
            <div className="mb-1 flex items-center justify-between px-2 py-1">
              <span className="text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                Type of Asset
              </span>
              {typeActive && (
                <button
                  type="button"
                  onClick={() => {
                    onSelectEntity('assets')
                    onSetAssetTypes([])
                  }}
                  className="text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                >
                  Reset
                </button>
              )}
            </div>

            <div className="max-h-[420px] space-y-1 overflow-y-auto pr-0.5">
              {/* Datasets parent + sub-types */}
              <div className="rounded-lg border border-slate-100 bg-slate-50/50 p-1 dark:border-slate-800 dark:bg-slate-800/30">
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    onClick={() => setDatasetsExpanded((v) => !v)}
                    aria-label="Toggle Datasets subtypes"
                    className="rounded p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800"
                  >
                    {datasetsExpanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      if (state.entity !== 'assets') {
                        onSelectEntity('assets')
                        onSetAssetTypes(DATASET_TYPE_VALUES)
                      } else {
                        onToggleGroupTypes(DATASET_TYPE_VALUES)
                      }
                    }}
                    className="flex flex-1 items-center justify-between rounded-md px-1.5 py-1 text-left text-xs font-semibold text-slate-800 hover:bg-white dark:text-slate-100 dark:hover:bg-slate-800"
                  >
                    <span className="flex items-center gap-2">
                      <span
                        className={`flex h-4 w-4 items-center justify-center rounded border ${
                          datasetsFull || datasetsPartial
                            ? 'border-emerald-600 bg-emerald-600 text-white'
                            : 'border-slate-300 bg-white dark:border-slate-600 dark:bg-slate-900'
                        }`}
                      >
                        {datasetsFull ? <Check className="h-3 w-3" /> : datasetsPartial ? <Minus className="h-3 w-3" /> : null}
                      </span>
                      <Database className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                      <span>Datasets</span>
                    </span>
                    <span className="text-[11px] font-normal tabular-nums text-slate-400">{datasetTotal}</span>
                  </button>
                </div>

                {datasetsExpanded && (
                  <div className="mt-1 space-y-0.5 pl-6">
                    {DATASET_SUBTYPES.map((sub) => {
                      const count = assetTypeCountMap.get(sub.value) ?? 0
                      const checked = state.entity === 'assets' && selectedTypesSet.has(sub.value)
                      return (
                        <button
                          key={sub.value}
                          type="button"
                          onClick={() => {
                            if (state.entity !== 'assets') {
                              onSelectEntity('assets')
                              onSetAssetTypes([sub.value])
                            } else {
                              onToggleAssetType(sub.value)
                            }
                          }}
                          className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-left text-xs transition-colors ${
                            checked
                              ? 'bg-emerald-50 font-medium text-emerald-800 dark:bg-emerald-950/60 dark:text-emerald-300'
                              : 'text-slate-600 hover:bg-white dark:text-slate-300 dark:hover:bg-slate-800'
                          }`}
                        >
                          <span className="flex items-center gap-2">
                            <span
                              className={`flex h-3.5 w-3.5 items-center justify-center rounded border ${
                                checked
                                  ? 'border-emerald-600 bg-emerald-600 text-white'
                                  : 'border-slate-300 bg-white dark:border-slate-600 dark:bg-slate-900'
                              }`}
                            >
                              {checked && <Check className="h-2.5 w-2.5" />}
                            </span>
                            <span>{sub.label}</span>
                          </span>
                          <span className="text-[11px] tabular-nums text-slate-400">{count}</span>
                        </button>
                      )
                    })}
                  </div>
                )}
              </div>

              {/* Charts parent + sub-types */}
              <div className="rounded-lg border border-slate-100 bg-slate-50/50 p-1 dark:border-slate-800 dark:bg-slate-800/30">
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    onClick={() => setChartsExpanded((v) => !v)}
                    aria-label="Toggle Charts subtypes"
                    className="rounded p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800"
                  >
                    {chartsExpanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      if (state.entity !== 'assets') {
                        onSelectEntity('assets')
                        onSetAssetTypes(CHART_TYPE_VALUES)
                      } else {
                        onToggleGroupTypes(CHART_TYPE_VALUES)
                      }
                    }}
                    className="flex flex-1 items-center justify-between rounded-md px-1.5 py-1 text-left text-xs font-semibold text-slate-800 hover:bg-white dark:text-slate-100 dark:hover:bg-slate-800"
                  >
                    <span className="flex items-center gap-2">
                      <span
                        className={`flex h-4 w-4 items-center justify-center rounded border ${
                          chartsFull || chartsPartial
                            ? 'border-emerald-600 bg-emerald-600 text-white'
                            : 'border-slate-300 bg-white dark:border-slate-600 dark:bg-slate-900'
                        }`}
                      >
                        {chartsFull ? <Check className="h-3 w-3" /> : chartsPartial ? <Minus className="h-3 w-3" /> : null}
                      </span>
                      <BarChart3 className="h-3.5 w-3.5 text-amber-600 dark:text-amber-400" />
                      <span>Charts</span>
                    </span>
                    <span className="text-[11px] font-normal tabular-nums text-slate-400">{chartTotal}</span>
                  </button>
                </div>

                {chartsExpanded && (
                  <div className="mt-1 space-y-0.5 pl-6">
                    {CHART_SUBTYPES.map((sub) => {
                      const count = assetTypeCountMap.get(sub.value) ?? 0
                      const checked = state.entity === 'assets' && selectedTypesSet.has(sub.value)
                      return (
                        <button
                          key={sub.value}
                          type="button"
                          onClick={() => {
                            if (state.entity !== 'assets') {
                              onSelectEntity('assets')
                              onSetAssetTypes([sub.value])
                            } else {
                              onToggleAssetType(sub.value)
                            }
                          }}
                          className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-left text-xs transition-colors ${
                            checked
                              ? 'bg-emerald-50 font-medium text-emerald-800 dark:bg-emerald-950/60 dark:text-emerald-300'
                              : 'text-slate-600 hover:bg-white dark:text-slate-300 dark:hover:bg-slate-800'
                          }`}
                        >
                          <span className="flex items-center gap-2">
                            <span
                              className={`flex h-3.5 w-3.5 items-center justify-center rounded border ${
                                checked
                                  ? 'border-emerald-600 bg-emerald-600 text-white'
                                  : 'border-slate-300 bg-white dark:border-slate-600 dark:bg-slate-900'
                              }`}
                            >
                              {checked && <Check className="h-2.5 w-2.5" />}
                            </span>
                            <span>{sub.label}</span>
                          </span>
                          <span className="text-[11px] tabular-nums text-slate-400">{count}</span>
                        </button>
                      )
                    })}
                  </div>
                )}
              </div>

              {/* Other top-level entity types: Columns, Glossary Terms, Tags, Domains */}
              <div className="border-t border-slate-100 pt-1.5 dark:border-slate-800">
                {entityItems.map((item) => {
                  const active = state.entity === item.mode
                  return (
                    <button
                      key={item.mode}
                      type="button"
                      onClick={() => {
                        onSelectEntity(active ? 'assets' : item.mode)
                        setOpenId(null)
                      }}
                      className={`flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-left text-xs font-medium transition-colors ${
                        active
                          ? 'bg-emerald-50 text-emerald-800 dark:bg-emerald-950/60 dark:text-emerald-300'
                          : 'text-slate-700 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800/70'
                      }`}
                    >
                      <span className="flex items-center gap-2">
                        {item.icon}
                        <span>{item.label}</span>
                      </span>
                      {active && <Check className="h-3.5 w-3.5 text-emerald-600" />}
                    </button>
                  )
                })}
              </div>
            </div>
          </div>
        )}
      </div>

      {/* 2. Platform */}
      <MultiSelectDropdown
        id="platform"
        icon={<Database className="h-3.5 w-3.5" />}
        label="Platform"
        buckets={facets?.platforms ?? []}
        selected={state.platforms}
        openId={openId}
        setOpenId={setOpenId}
        onToggle={(v) => onToggleMulti('platform', v)}
        onClear={() => onClearKey('platform')}
        formatLabel={(b) => platformLabel(b.value)}
        renderIcon={(b) => <PlatformIcon platform={b.value} className="h-3.5 w-3.5 shrink-0" />}
      />

      {/* 3. Data Product */}
      <MultiSelectDropdown
        id="data_product"
        icon={<Package className="h-3.5 w-3.5" />}
        label="Data Product"
        buckets={facets?.data_products ?? []}
        selected={state.dataProducts}
        openId={openId}
        setOpenId={setOpenId}
        onToggle={(v) => onToggleMulti('data_product', v)}
        onClear={() => onClearKey('data_product')}
        emptyText="No data products linked"
      />

      {/* 4. Owner */}
      <MultiSelectDropdown
        id="owner"
        icon={<User className="h-3.5 w-3.5" />}
        label="Owner"
        buckets={facets?.owners ?? []}
        selected={state.owners}
        openId={openId}
        setOpenId={setOpenId}
        onToggle={(v) => onToggleMulti('owner', v)}
        onClear={() => onClearKey('owner')}
      />

      {/* 5. Domain */}
      <MultiSelectDropdown
        id="domain"
        icon={<Globe className="h-3.5 w-3.5" />}
        label="Domain"
        buckets={facets?.domains ?? []}
        selected={state.domains}
        openId={openId}
        setOpenId={setOpenId}
        onToggle={(v) => onToggleMulti('domain', v)}
        onClear={() => onClearKey('domain')}
      />

      {/* 6. Tag */}
      <MultiSelectDropdown
        id="tag"
        icon={<Tag className="h-3.5 w-3.5" />}
        label="Tag"
        buckets={facets?.tags ?? []}
        selected={state.tags}
        openId={openId}
        setOpenId={setOpenId}
        onToggle={(v) => onToggleMulti('tag', v)}
        onClear={() => onClearKey('tag')}
        formatLabel={(b) => (b.group_name ? `${b.group_name}: ${b.label}` : b.label)}
        renderIcon={(b) =>
          b.color_key ? (
            <span className={`inline-block h-2 w-2 shrink-0 rounded-full ${tagColorDotClass(b.color_key)}`} />
          ) : null
        }
      />

      {/* 7. Certification */}
      <MultiSelectDropdown
        id="certification"
        icon={<ShieldCheck className="h-3.5 w-3.5" />}
        label="Certification"
        buckets={facets?.certifications ?? []}
        selected={state.certifications}
        openId={openId}
        setOpenId={setOpenId}
        onToggle={(v) => onToggleMulti('certification', v)}
        onClear={() => onClearKey('certification')}
        formatLabel={(b) => certificationDisplayLabel(b.value)}
        searchable={false}
      />

      {/* + More (secondary warehouse/security filters kept out of the way) */}
      {state.entity === 'assets' && (
        <div ref={moreRef} className="relative">
          <FilterPillButton
            icon={<SlidersHorizontal className="h-3.5 w-3.5" />}
            label="More"
            activeCount={moreActiveCount}
            open={openId === 'more'}
            onToggle={() => setOpenId(openId === 'more' ? null : 'more')}
          />

          {openId === 'more' && (
            <div className="absolute right-0 top-full z-40 mt-1.5 w-80 max-w-[90vw] space-y-3 rounded-xl border border-slate-200 bg-white p-3 shadow-lg dark:border-slate-700 dark:bg-slate-900">
              <div className="max-h-96 space-y-3 overflow-y-auto pr-1">
                {/* Security toggles */}
                <div>
                  <div className="mb-1.5 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                    Security &amp; Compliance
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    <button
                      type="button"
                      onClick={() => onToggleBool('pii', !state.pii)}
                      className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-[11px] font-medium ${
                        state.pii
                          ? 'border-rose-300 bg-rose-50 text-rose-700 dark:border-rose-700 dark:bg-rose-950/60 dark:text-rose-300'
                          : 'border-slate-200 text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:text-slate-300'
                      }`}
                    >
                      PII ({facets?.security.pii_count ?? 0})
                    </button>
                    <button
                      type="button"
                      onClick={() => onToggleBool('has_policy', !state.hasPolicy)}
                      className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-[11px] font-medium ${
                        state.hasPolicy
                          ? 'border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-700 dark:bg-amber-950/60 dark:text-amber-300'
                          : 'border-slate-200 text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:text-slate-300'
                      }`}
                    >
                      <Shield className="h-3 w-3" /> Policy ({facets?.security.has_policy_count ?? 0})
                    </button>
                    <button
                      type="button"
                      onClick={() => onToggleBool('is_secure', !state.isSecure)}
                      className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-[11px] font-medium ${
                        state.isSecure
                          ? 'border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-700 dark:bg-amber-950/60 dark:text-amber-300'
                          : 'border-slate-200 text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:text-slate-300'
                      }`}
                    >
                      <Lock className="h-3 w-3" /> Secure ({facets?.security.is_secure_count ?? 0})
                    </button>
                  </div>
                </div>

                {/* Tier */}
                {(facets?.tiers.length ?? 0) > 0 && (
                  <div>
                    <div className="mb-1 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                      Tier
                    </div>
                    <div className="space-y-0.5">
                      {(facets?.tiers ?? []).map((b) => {
                        const checked = state.tiers.some((t) => t.toLowerCase() === b.value.toLowerCase())
                        return (
                          <button
                            key={b.value}
                            type="button"
                            onClick={() => onToggleMulti('tier', b.value)}
                            className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-xs ${
                              checked
                                ? 'bg-emerald-50 font-medium text-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300'
                                : 'text-slate-600 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800'
                            }`}
                          >
                            <span>{tierDisplayLabel(b.value)}</span>
                            <span className="tabular-nums text-slate-400">{b.count}</span>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )}

                {/* Database / Workspace */}
                {(facets?.databases.length ?? 0) > 0 && (
                  <div>
                    <div className="mb-1 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                      {dbTitle}
                    </div>
                    <div className="max-h-32 space-y-0.5 overflow-y-auto">
                      {(facets?.databases ?? []).map((b) => {
                        const checked = state.databases.some((d) => d.toLowerCase() === b.value.toLowerCase())
                        return (
                          <button
                            key={b.value}
                            type="button"
                            onClick={() => onToggleMulti('database', b.value)}
                            className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-xs ${
                              checked
                                ? 'bg-emerald-50 font-medium text-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300'
                                : 'text-slate-600 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800'
                            }`}
                          >
                            <span className="truncate font-mono text-[11px]">{b.label}</span>
                            <span className="tabular-nums text-slate-400">{b.count}</span>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )}

                {/* Schema */}
                {!hideSchema && (facets?.schemas.length ?? 0) > 0 && (
                  <div>
                    <div className="mb-1 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                      Schema
                    </div>
                    <div className="max-h-32 space-y-0.5 overflow-y-auto">
                      {(facets?.schemas ?? []).map((b) => {
                        const checked = state.schemas.some((s) => s.toLowerCase() === b.value.toLowerCase())
                        return (
                          <button
                            key={b.value}
                            type="button"
                            onClick={() => onToggleMulti('schema', b.value)}
                            className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-xs ${
                              checked
                                ? 'bg-emerald-50 font-medium text-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300'
                                : 'text-slate-600 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800'
                            }`}
                          >
                            <span className="truncate font-mono text-[11px]">{b.label}</span>
                            <span className="tabular-nums text-slate-400">{b.count}</span>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )}

                {/* Policy Kind */}
                {(facets?.security.policy_kinds.length ?? 0) > 0 && (
                  <div>
                    <div className="mb-1 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                      Policy Kind
                    </div>
                    <div className="space-y-0.5">
                      {(facets?.security.policy_kinds ?? []).map((b) => {
                        const checked = state.policyKinds.some((p) => p.toLowerCase() === b.value.toLowerCase())
                        return (
                          <button
                            key={b.value}
                            type="button"
                            onClick={() => onToggleMulti('policy_kind', b.value)}
                            className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-xs ${
                              checked
                                ? 'bg-emerald-50 font-medium text-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300'
                                : 'text-slate-600 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800'
                            }`}
                          >
                            <span>{policyKindLabel(b.value)}</span>
                            <span className="tabular-nums text-slate-400">{b.count}</span>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  )
}
