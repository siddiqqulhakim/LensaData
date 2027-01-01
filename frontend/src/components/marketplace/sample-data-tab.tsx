import { EyeOff, Table2 } from 'lucide-react'
import type { MarketplaceProductSampleDataResponse } from '@/api/client'
import { Badge, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'
import { SampleDataTable } from '@/components/sample-data-table'
import { maskedBadgeClass } from '@/lib/badges'

export function MarketplaceSampleDataTab({
  isLoading,
  data,
}: {
  isLoading: boolean
  data?: MarketplaceProductSampleDataResponse
}) {
  return (
    <div className="space-y-4">
      {isLoading && <Card><CardContent className="p-6 text-sm text-slate-500">Loading redacted sample data…</CardContent></Card>}
      {!isLoading && (data?.assets ?? []).length === 0 && (
        <Card><CardContent className="p-6 text-sm text-slate-500">No primary assets with sample data available.</CardContent></Card>
      )}
      {(data?.assets ?? []).map((entry) => {
        const sd = entry.sample_data
        return (
          <Card key={entry.asset_id}>
            <CardHeader className="pb-2">
              <CardTitle className="flex flex-wrap items-center justify-between gap-2 text-sm">
                <span className="inline-flex items-center gap-1.5 font-mono">
                  <Table2 className="h-4 w-4 text-emerald-600" /> {entry.name}
                </span>
                <span className="text-xs font-normal text-slate-500">
                  {sd.has_sample_data ? `${sd.row_count_sampled} sampled rows` : 'Not sampled'}
                </span>
              </CardTitle>
            </CardHeader>
            <CardContent>
              {!sd.has_sample_data ? (
                <p className="text-xs text-slate-500">Sample data has not been captured for this asset yet.</p>
              ) : (
                <div className="space-y-2.5">
                  {sd.redacted_columns.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
                      <EyeOff className="h-3.5 w-3.5 shrink-0" />
                      <span>Sensitive / masked columns automatically redacted:</span>
                      {sd.redacted_columns.map((c) => (
                        <Badge key={c} variant="palette" className={`${maskedBadgeClass} font-mono !text-[10px]`}>{c}</Badge>
                      ))}
                    </div>
                  )}
                  <div className="overflow-hidden rounded-lg border border-slate-200 dark:border-slate-800">
                    <SampleDataTable columns={sd.columns} rows={sd.rows} showRowIndex={false} maxHeightClass="max-h-[420px]" />
                  </div>
                </div>
              )}
            </CardContent>
          </Card>
        )
      })}
    </div>
  )
}
