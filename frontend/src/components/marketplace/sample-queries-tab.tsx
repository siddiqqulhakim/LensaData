import { Copy, FileCode2 } from 'lucide-react'
import type { MarketplaceProductDetail } from '@/api/client'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle } from '@/components/ui'

export function MarketplaceSampleQueriesTab({
  queries,
  onCopySql,
}: {
  queries: MarketplaceProductDetail['sample_queries']
  onCopySql: (sql: string) => void
}) {
  return (
    <div className="space-y-4">
      {queries.length === 0 ? (
        <Card><CardContent className="p-6 text-sm text-slate-500">No usage examples or public sample queries available for this product.</CardContent></Card>
      ) : (
        queries.map((sq) => (
          <Card key={sq.id}>
            <CardHeader className="flex flex-row items-start justify-between gap-3 space-y-0 pb-2">
              <div>
                <CardTitle className="flex items-center gap-2 text-sm">
                  <FileCode2 className="h-4 w-4 text-emerald-600" /> {sq.title}
                  <Badge variant="outline" className="!text-[10px]">
                    {sq.source === 'snowflake_listing' ? 'Snowflake Listing' : sq.source}
                  </Badge>
                </CardTitle>
                {sq.description && <p className="mt-1 text-xs text-slate-500">{sq.description}</p>}
              </div>
              <Button variant="outline" size="sm" onClick={() => onCopySql(sq.sql_text)}>
                <Copy className="h-3.5 w-3.5" /> Copy SQL
              </Button>
            </CardHeader>
            <CardContent>
              <pre className="max-h-72 overflow-auto rounded-lg border border-slate-200 bg-slate-50 p-3 font-mono text-xs text-slate-700 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-300">
                {sq.sql_text}
              </pre>
            </CardContent>
          </Card>
        ))
      )}
    </div>
  )
}
