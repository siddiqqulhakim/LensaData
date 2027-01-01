import type { SemanticViewMetadata } from '@/api/client'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui'

export function SemanticViewPanel({ semanticView }: { semanticView: SemanticViewMetadata }) {
  const logicalTables = (semanticView.logical_tables ?? []) as Array<Record<string, unknown>>
  const dimensions = (semanticView.dimensions ?? []) as Array<Record<string, unknown>>
  const facts = (semanticView.facts ?? []) as Array<Record<string, unknown>>
  const metrics = (semanticView.metrics ?? []) as Array<Record<string, unknown>>
  const relationships = (semanticView.relationships ?? []) as Array<Record<string, unknown>>
  if (
    logicalTables.length === 0 &&
    dimensions.length === 0 &&
    facts.length === 0 &&
    metrics.length === 0 &&
    relationships.length === 0
  ) {
    return null
  }
  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle className="text-sm font-semibold text-slate-600 dark:text-slate-300">Semantic View Structure</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-xs">
        {logicalTables.length > 0 && (
          <div>
            <div className="mb-1.5 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
              Logical Tables ({logicalTables.length})
            </div>
            <div className="grid gap-2 sm:grid-cols-2">
              {logicalTables.map((t, i) => (
                <div key={i} className="rounded-lg border border-slate-200 p-2.5 dark:border-slate-800">
                  <div className="font-mono font-semibold text-slate-800 dark:text-slate-200">{String(t.name ?? '')}</div>
                  {Boolean(t.base_table) && <div className="mt-0.5 font-mono text-[11px] text-slate-500">Base: {String(t.base_table)}</div>}
                  {Boolean(t.comment) && <div className="mt-1 text-slate-600 dark:text-slate-400">{String(t.comment)}</div>}
                </div>
              ))}
            </div>
          </div>
        )}
        <div className="grid gap-3 md:grid-cols-3">
          {([
            ['Dimensions', dimensions],
            ['Facts', facts],
            ['Metrics', metrics],
          ] as Array<[string, Array<Record<string, unknown>>]>).map(([label, items]) => (
            <div key={label} className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
              <div className="mb-2 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                {label} ({items.length})
              </div>
              {items.length === 0 ? (
                <div className="text-slate-400">None</div>
              ) : (
                <ul className="space-y-1.5">
                  {items.map((it, idx) => (
                    <li key={idx} className="border-b border-slate-100 pb-1 last:border-0 last:pb-0 dark:border-slate-800/70">
                      <div className="font-mono font-medium text-slate-800 dark:text-slate-200">{String(it.name ?? '')}</div>
                      {Boolean(it.expr) && <div className="truncate font-mono text-[11px] text-slate-500" title={String(it.expr)}>{String(it.expr)}</div>}
                      {Boolean(it.comment) && <div className="text-[11px] text-slate-500">{String(it.comment)}</div>}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          ))}
        </div>
        {relationships.length > 0 && (
          <div>
            <div className="mb-1.5 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
              Relationships ({relationships.length})
            </div>
            <div className="space-y-1">
              {relationships.map((r, i) => (
                <div key={i} className="flex flex-wrap items-center gap-2 rounded border border-slate-200 px-2.5 py-1.5 font-mono dark:border-slate-800">
                  <span className="font-semibold">{String(r.name ?? `rel_${i + 1}`)}</span>
                  <span className="text-slate-500">{String(r.from_table ?? '')} → {String(r.to_table ?? '')}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
