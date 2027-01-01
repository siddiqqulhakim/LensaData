import { EyeOff } from 'lucide-react'
import type { AssetSampleData } from '@/api/client'
import { Badge, Card, CardContent } from '@/components/ui'
import { SampleDataTable } from '@/components/sample-data-table'
import { maskedBadgeClass } from '@/lib/badges'
import { formatDateTime, relativeTime } from '@/lib/utils'

export function SampleDataTab({ sampleData }: { sampleData: { isLoading: boolean; isError: boolean; data?: AssetSampleData } }) {
  if (sampleData.isLoading) {
    return <Card><CardContent className="p-6 text-sm text-slate-500">Loading sample data…</CardContent></Card>
  }
  if (sampleData.isError || !sampleData.data) {
    return <Card><CardContent className="p-6 text-sm text-slate-500">Sample data could not be loaded.</CardContent></Card>
  }
  const data = sampleData.data
  if (!data.has_sample_data) {
    return (
      <Card>
        <CardContent className="rounded-lg p-8 text-center">
          <p className="text-sm font-medium text-slate-600 dark:text-slate-300">No sample data recorded yet</p>
          <p className="mt-1 text-xs text-slate-500">
            Enable <span className="font-mono">Include Sample Data</span> in Settings → Ingestion on the Snowflake service and run ingestion.
          </p>
        </CardContent>
      </Card>
    )
  }
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <Badge variant="outline">{data.row_count_sampled} row{data.row_count_sampled === 1 ? '' : 's'} sampled (limit {data.row_limit})</Badge>
        {data.sampled_at && (
          <span className="text-slate-500" title={formatDateTime(data.sampled_at)}>
            Sampled {relativeTime(data.sampled_at)}
          </span>
        )}
        {data.redacted_columns.length > 0 && (
          <Badge variant="palette" className={maskedBadgeClass}>
            <span className="inline-flex items-center gap-1">
              <EyeOff className="h-3 w-3" /> {data.redacted_columns.length} redacted: {data.redacted_columns.join(', ')}
            </span>
          </Badge>
        )}
      </div>

      {data.warnings.length > 0 && (
        <div className="rounded-lg border border-amber-200 bg-amber-50/70 px-3 py-2 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
          {data.warnings.map((w, i) => <div key={i}>{w}</div>)}
        </div>
      )}

      <Card>
        <CardContent className="p-0">
          <SampleDataTable columns={data.columns} rows={data.rows} />
        </CardContent>
      </Card>
    </div>
  )
}
