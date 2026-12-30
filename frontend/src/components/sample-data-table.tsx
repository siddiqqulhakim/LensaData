import { EyeOff } from 'lucide-react'
import type { AssetSampleData } from '@/api/client'
import { maskedBadgeClass } from '@/lib/badges'

export function SampleDataTable({
  columns,
  rows,
  showRowIndex = true,
  maxHeightClass = 'max-h-[540px]',
}: {
  columns: AssetSampleData['columns']
  rows: AssetSampleData['rows']
  showRowIndex?: boolean
  maxHeightClass?: string
}) {
  return (
    <div className={`${maxHeightClass} overflow-auto`}>
      <table className="w-full text-left text-xs">
        <thead className="sticky top-0 z-10 border-b border-slate-200 bg-slate-50 text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900">
          <tr>
            {showRowIndex && <th className="px-3 py-2 font-medium text-slate-400">#</th>}
            {columns.map((c) => (
              <th key={c.name} className="whitespace-nowrap px-3 py-2 font-mono font-medium">
                <div className="inline-flex items-center gap-1.5">
                  <span>{c.name}</span>
                  {(c.redacted || c.is_masked) && (
                    <span
                      title={c.redact_reason || 'Redacted sensitive column'}
                      className={`inline-flex items-center gap-0.5 rounded border px-1 py-0.5 text-[9px] font-semibold uppercase leading-none ${maskedBadgeClass}`}
                    >
                      <EyeOff className="h-2.5 w-2.5" /> {c.is_masked ? 'Masked' : 'Redacted'}
                    </span>
                  )}
                </div>
                {c.data_type && <div className="text-[10px] font-normal text-slate-400">{c.data_type}</div>}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
          {rows.length === 0 ? (
            <tr>
              <td colSpan={Math.max(1, columns.length + (showRowIndex ? 1 : 0))} className="px-4 py-8 text-center text-slate-500">
                0 rows returned from preview query.
              </td>
            </tr>
          ) : (
            rows.map((row, idx) => (
              <tr key={idx} className="hover:bg-slate-50/70 dark:hover:bg-slate-800/30">
                {showRowIndex && <td className="px-3 py-2 font-mono text-slate-400">{idx + 1}</td>}
                {columns.map((c) => {
                  const rawVal = row[c.name]
                  const isRedacted = c.redacted || rawVal === '[REDACTED]'
                  const display =
                    rawVal === null || rawVal === undefined
                      ? 'NULL'
                      : typeof rawVal === 'object'
                        ? JSON.stringify(rawVal)
                        : String(rawVal)
                  return (
                    <td
                      key={c.name}
                      className={`max-w-[280px] truncate px-3 py-2 font-mono ${
                        isRedacted
                          ? 'text-amber-700 dark:text-amber-300'
                          : rawVal === null || rawVal === undefined
                            ? 'italic text-slate-400'
                            : 'text-slate-700 dark:text-slate-300'
                      }`}
                      title={display}
                    >
                      {display}
                    </td>
                  )
                })}
              </tr>
            ))
          )}
        </tbody>
      </table>
    </div>
  )
}
