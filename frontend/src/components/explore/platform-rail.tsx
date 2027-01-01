import { Layers } from 'lucide-react'
import type { CatalogFacetBucket } from '@/api/client'
import { PlatformIcon } from '@/components/platform-icon'
import { platformLabel } from '@/lib/platforms'

interface PlatformRailProps {
  platforms: CatalogFacetBucket[]
  totalAssets: number
  selectedPlatforms: string[]
  isLoading?: boolean
  onTogglePlatform: (platform: string) => void
  onClearPlatforms: () => void
}

export function ExplorePlatformRail({
  platforms,
  totalAssets,
  selectedPlatforms,
  isLoading,
  onTogglePlatform,
  onClearPlatforms,
}: PlatformRailProps) {
  const selectedSet = new Set(selectedPlatforms.map((p) => p.toLowerCase()))
  const isAll = selectedSet.size === 0

  return (
    <aside
      aria-label="Platforms"
      className="rounded-xl border border-slate-200 bg-white p-2.5 shadow-xs dark:border-slate-800 dark:bg-slate-900"
    >
      <div className="mb-2 flex items-center justify-between px-2 pt-0.5">
        <span className="text-[11px] font-semibold uppercase tracking-wider text-slate-400">
          Platforms
        </span>
        {!isAll && (
          <button
            type="button"
            onClick={onClearPlatforms}
            className="text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
          >
            All
          </button>
        )}
      </div>

      <nav className="space-y-1">
        <button
          type="button"
          onClick={onClearPlatforms}
          aria-pressed={isAll}
          className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium transition-colors ${
            isAll
              ? 'bg-emerald-50 text-emerald-800 ring-1 ring-emerald-200 dark:bg-emerald-950/50 dark:text-emerald-300 dark:ring-emerald-800/70'
              : 'text-slate-600 hover:bg-slate-50 hover:text-slate-900 dark:text-slate-300 dark:hover:bg-slate-800/60'
          }`}
        >
          <span className="flex min-w-0 items-center gap-2">
            <span
              className={`flex h-7 w-7 shrink-0 items-center justify-center rounded-md ${
                isAll
                  ? 'bg-emerald-600 text-white'
                  : 'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400'
              }`}
            >
              <Layers className="h-3.5 w-3.5" />
            </span>
            <span className="truncate">All Platforms</span>
          </span>
          <span
            className={`shrink-0 rounded-full px-2 py-0.5 text-[11px] font-semibold tabular-nums ${
              isAll
                ? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900/70 dark:text-emerald-200'
                : 'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400'
            }`}
          >
            {totalAssets}
          </span>
        </button>

        {isLoading && platforms.length === 0 && (
          <div className="space-y-1.5 pt-1">
            {[0, 1, 2].map((i) => (
              <div key={i} className="h-10 animate-pulse rounded-lg bg-slate-100 dark:bg-slate-800/60" />
            ))}
          </div>
        )}

        {platforms.map((bucket) => {
          const active = selectedSet.has(bucket.value.toLowerCase())
          const label = platformLabel(bucket.value)
          return (
            <button
              key={bucket.value}
              type="button"
              onClick={() => onTogglePlatform(bucket.value)}
              aria-pressed={active}
              title={`${label} (${bucket.count})`}
              className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium transition-colors ${
                active
                  ? 'bg-emerald-50 text-emerald-800 ring-1 ring-emerald-200 dark:bg-emerald-950/50 dark:text-emerald-300 dark:ring-emerald-800/70'
                  : 'text-slate-700 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-800/60'
              }`}
            >
              <span className="flex min-w-0 items-center gap-2">
                <span
                  className={`flex h-7 w-7 shrink-0 items-center justify-center rounded-md border ${
                    active
                      ? 'border-emerald-200 bg-white dark:border-emerald-800 dark:bg-slate-900'
                      : 'border-slate-200/80 bg-white dark:border-slate-700/80 dark:bg-slate-950'
                  }`}
                >
                  <PlatformIcon platform={bucket.value} className="h-4 w-4" />
                </span>
                <span className="truncate">{label}</span>
              </span>
              <span
                className={`shrink-0 rounded-full px-2 py-0.5 text-[11px] font-semibold tabular-nums ${
                  active
                    ? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900/70 dark:text-emerald-200'
                    : 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-400'
                }`}
              >
                {bucket.count}
              </span>
            </button>
          )
        })}

        {!isLoading && platforms.length === 0 && (
          <p className="px-2 py-3 text-center text-[11px] text-slate-400">No platforms</p>
        )}
      </nav>
    </aside>
  )
}
