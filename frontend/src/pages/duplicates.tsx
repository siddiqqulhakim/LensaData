import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { ArrowLeftRight, CopyCheck, Layers, Sparkles, TriangleAlert } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { DuplicateAssetRef } from '@/api/client'
import { Badge, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { PlatformIcon } from '@/components/platform-icon'
import { domainBadgeClass, typeBadgeClass } from '@/lib/badges'
import { useHasAnyPermission, NAV_PERMS } from '@/hooks/auth'
import { ForbiddenPage } from '@/pages/errors'

function AssetRefBox({ asset }: { asset: DuplicateAssetRef }) {
  return (
    <Link
      to={`/table/${encodeURIComponent(asset.asset_key)}/schema`}
      className="group block min-w-0 flex-1 rounded-lg border border-slate-200 bg-slate-50/60 p-3 transition-colors hover:border-emerald-400 hover:bg-white dark:border-slate-800 dark:bg-slate-900/50 dark:hover:border-emerald-700"
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <PlatformIcon platform={asset.platform} className="h-3.5 w-3.5 shrink-0" />
        <span className="truncate text-sm font-semibold text-emerald-700 group-hover:underline dark:text-emerald-400">
          {asset.name}
        </span>
        <Badge variant="palette" className={typeBadgeClass(asset.asset_type)}>
          {asset.asset_type}
        </Badge>
      </div>
      <div className="mt-1 truncate font-mono text-[11px] text-slate-500">{asset.asset_key}</div>
      <div className="mt-2 flex flex-wrap items-center gap-2 text-[11px] text-slate-500">
        {asset.domain_slug && (
          <Badge variant="palette" className={`${domainBadgeClass(asset.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>
            {asset.domain_name || asset.domain_slug}
          </Badge>
        )}
        <span className="inline-flex items-center gap-1">
          <Layers className="h-3 w-3" /> {asset.column_count} cols
        </span>
        <span className="truncate text-slate-400">
          {asset.database_name}.{asset.schema_name}
        </span>
      </div>
    </Link>
  )
}

export default function DuplicatesPage() {
  const canRead = useHasAnyPermission(NAV_PERMS.duplicates)
  const canSettings = useHasAnyPermission(NAV_PERMS.settingsDiagnostics)
  const [minSimilarity, setMinSimilarity] = useState('0.88')
  const [excludeLineage, setExcludeLineage] = useState(true)
  const [crossDomainOnly, setCrossDomainOnly] = useState(false)

  const query = useQuery({
    queryKey: ['governance-duplicates', minSimilarity, excludeLineage, crossDomainOnly],
    queryFn: () =>
      api.governanceDuplicates({
        min_similarity: Number(minSimilarity),
        limit: 50,
        exclude_lineage: excludeLineage,
        cross_domain_only: crossDomainOnly,
      }),
    enabled: canRead,
    retry: false,
  })

  if (!canRead) return <ForbiddenPage />

  const pairs = query.data?.pairs ?? []
  const vectorReady = query.data?.vector_ready ?? false

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <CopyCheck className="h-6 w-6 text-emerald-600" />
            Potential Duplicates
          </h1>
          <p className="mt-0.5 text-sm text-slate-600 dark:text-slate-300">
            Detect redundant or near-duplicate tables across schemas and domains using 100% local ParadeDB vector embeddings.
          </p>
        </div>
        <Badge variant="palette" className="border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-300">
          <span className="inline-flex items-center gap-1">
            <Sparkles className="h-3 w-3" /> Local Vector Engine
          </span>
        </Badge>
      </div>

      {/* Filter controls */}
      <Card>
        <CardContent className="flex flex-wrap items-center gap-4 py-3">
          <div className="flex items-center gap-2">
            <span className="text-xs font-medium text-slate-600 dark:text-slate-300">Min similarity</span>
            <SelectMenu
              value={minSimilarity}
              onValueChange={setMinSimilarity}
              ariaLabel="Minimum similarity threshold"
              size="sm"
              className="w-28"
              options={[
                { value: '0.80', label: '≥ 80%' },
                { value: '0.85', label: '≥ 85%' },
                { value: '0.88', label: '≥ 88%' },
                { value: '0.92', label: '≥ 92%' },
                { value: '0.95', label: '≥ 95%' },
              ]}
            />
          </div>

          <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
            <input
              type="checkbox"
              checked={excludeLineage}
              onChange={(e) => setExcludeLineage(e.target.checked)}
              className="h-3.5 w-3.5 rounded border-slate-300 text-emerald-600 focus:ring-emerald-500"
            />
            Exclude direct lineage parent-child pairs
          </label>

          <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
            <input
              type="checkbox"
              checked={crossDomainOnly}
              onChange={(e) => setCrossDomainOnly(e.target.checked)}
              className="h-3.5 w-3.5 rounded border-slate-300 text-emerald-600 focus:ring-emerald-500"
            />
            Cross-domain only
          </label>

          <div className="ml-auto text-xs text-slate-500">
            {query.isLoading ? 'Scanning…' : `${pairs.length} candidate pair${pairs.length === 1 ? '' : 's'}`}
          </div>
        </CardContent>
      </Card>

      {query.error && (
        <div className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300">
          <TriangleAlert className="h-4 w-4" />
          {query.error instanceof ApiError ? `${query.error.status} ${query.error.message}` : String(query.error)}
        </div>
      )}

      {query.isLoading ? (
        <div className="space-y-3">
          {[0, 1, 2].map((i) => (
            <div key={i} className="h-28 animate-pulse rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900" />
          ))}
        </div>
      ) : !vectorReady ? (
        <Card>
          <CardContent className="flex flex-col items-center justify-center py-12 text-center">
            <Sparkles className="h-10 w-10 text-slate-300 dark:text-slate-600" />
            <h3 className="mt-3 text-sm font-semibold">Vector embeddings not populated yet</h3>
            <p className="mt-1 max-w-md text-xs text-slate-500">
              Run a local embedding backfill to enable duplicate detection, hybrid semantic search, and auto-suggestions.
            </p>
            {canSettings && (
              <Link
                to="/settings?tab=diagnostics"
                className="mt-4 inline-flex items-center rounded-md bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-700"
              >
                Open Settings → Diagnostics
              </Link>
            )}
          </CardContent>
        </Card>
      ) : pairs.length === 0 ? (
        <Card>
          <CardContent className="flex flex-col items-center justify-center py-12 text-center">
            <CopyCheck className="h-10 w-10 text-emerald-500/60" />
            <h3 className="mt-3 text-sm font-semibold">No potential duplicates found</h3>
            <p className="mt-1 text-xs text-slate-500">
              No asset pairs exceed {Math.round(Number(minSimilarity) * 100)}% vector similarity under the current filters.
            </p>
          </CardContent>
        </Card>
      ) : (
        <div className="space-y-3">
          {pairs.map((pair) => (
            <Card key={`${pair.left.id}-${pair.right.id}`}>
              <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2 pb-2 pt-3">
                <CardTitle className="flex flex-wrap items-center gap-2 text-xs font-medium text-slate-600 dark:text-slate-300">
                  <Badge
                    variant="palette"
                    className={
                      pair.similarity_score >= 0.94
                        ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300'
                        : 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300'
                    }
                  >
                    {(pair.similarity_score * 100).toFixed(1)}% vector match
                  </Badge>
                  <Badge variant="secondary">
                    {pair.shared_columns_count} shared cols ({Math.round(pair.column_overlap_ratio * 100)}% overlap)
                  </Badge>
                  {!pair.same_domain && (
                    <Badge variant="palette" className="border-indigo-200 bg-indigo-50 text-indigo-700 dark:border-indigo-900 dark:bg-indigo-950/40 dark:text-indigo-300">
                      Cross-domain
                    </Badge>
                  )}
                </CardTitle>
              </CardHeader>
              <CardContent className="flex flex-col items-stretch gap-3 pb-4 pt-1 md:flex-row md:items-center">
                <AssetRefBox asset={pair.left} />
                <div className="flex shrink-0 items-center justify-center text-slate-400">
                  <ArrowLeftRight className="h-4 w-4" />
                </div>
                <AssetRefBox asset={pair.right} />
              </CardContent>
            </Card>
          ))}
        </div>
      )}
    </div>
  )
}
