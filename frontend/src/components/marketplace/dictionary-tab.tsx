import { useMemo, useState } from 'react'
import { BookOpen, EyeOff, KeyRound, Search } from 'lucide-react'
import type { MarketplaceProductDetail } from '@/api/client'
import { Badge, Card, CardContent, CardHeader, CardTitle, Input } from '@/components/ui'
import { keyBadgeClass, maskedBadgeClass } from '@/lib/badges'

export function MarketplaceDictionaryTab({
  dictionary,
}: {
  dictionary: MarketplaceProductDetail['dictionary']
}) {
  const [dictSearch, setDictSearch] = useState('')

  const filteredDictionary = useMemo(() => {
    const q = dictSearch.trim().toLowerCase()
    if (!q) return dictionary
    return dictionary
      .map((asset) => ({
        ...asset,
        columns: asset.columns.filter(
          (c) =>
            c.name.toLowerCase().includes(q) ||
            (c.description || '').toLowerCase().includes(q) ||
            (c.data_type || '').toLowerCase().includes(q) ||
            asset.asset_name.toLowerCase().includes(q),
        ),
      }))
      .filter((a) => a.columns.length > 0 || a.asset_name.toLowerCase().includes(q) || a.asset_fqn.toLowerCase().includes(q))
  }, [dictionary, dictSearch])

  return (
    <div className="space-y-4">
      <div className="relative max-w-md">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
        <Input
          value={dictSearch}
          onChange={(e) => setDictSearch(e.target.value)}
          placeholder="Filter columns by name, type, or description…"
          className="pl-8"
        />
      </div>
      {filteredDictionary.length === 0 ? (
        <Card><CardContent className="p-6 text-sm text-slate-500">No dictionary columns match your search.</CardContent></Card>
      ) : (
        filteredDictionary.map((group) => (
          <Card key={group.asset_id || group.asset_fqn}>
            <CardHeader className="pb-2">
              <CardTitle className="flex items-center justify-between text-sm">
                <span className="font-mono">{group.asset_name}</span>
                <span className="font-mono text-[11px] font-normal text-slate-400">{group.asset_fqn}</span>
              </CardTitle>
            </CardHeader>
            <CardContent className="p-0">
              {group.columns.length === 0 ? (
                <p className="border-t border-slate-100 px-4 py-3 text-xs text-slate-500 dark:border-slate-800">
                  Featured object declared in Snowflake Listing Data Dictionary. Mount/scan this database into LensaData Catalog to inspect full column schemas.
                </p>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full text-left text-xs">
                    <thead className="border-y border-slate-200 bg-slate-50 text-[11px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-slate-900">
                      <tr>
                        <th className="px-4 py-2">Column</th>
                        <th className="px-4 py-2">Data Type</th>
                        <th className="px-4 py-2">Description</th>
                        <th className="px-4 py-2">Glossary Terms</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                      {group.columns.map((c) => (
                        <tr key={c.name}>
                          <td className="px-4 py-2 font-mono font-medium">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span>{c.name}</span>
                              {c.is_primary_key && (
                                <Badge variant="palette" className={`${keyBadgeClass} !px-1 !py-0 !text-[9px]`}>
                                  <KeyRound className="mr-0.5 inline h-2.5 w-2.5" /> PK
                                </Badge>
                              )}
                              {c.is_masked && (
                                <Badge variant="palette" className={`${maskedBadgeClass} !px-1 !py-0 !text-[9px]`}>
                                  <EyeOff className="mr-0.5 inline h-2.5 w-2.5" /> Masked
                                </Badge>
                              )}
                            </div>
                          </td>
                          <td className="px-4 py-2 font-mono text-slate-500">{c.data_type || '—'}</td>
                          <td className="px-4 py-2 text-slate-600 dark:text-slate-300">{c.description || '—'}</td>
                          <td className="px-4 py-2">
                            <div className="flex flex-wrap gap-1">
                              {c.glossary_terms.map((gt) => (
                                <Badge key={gt.id} variant="outline" className="inline-flex items-center gap-1 !text-[10px]">
                                  <BookOpen className="h-2.5 w-2.5" /> {gt.name}
                                </Badge>
                              ))}
                              {c.glossary_terms.length === 0 && <span className="text-slate-400">—</span>}
                            </div>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </CardContent>
          </Card>
        ))
      )}
    </div>
  )
}
