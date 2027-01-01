import { memo, useState } from 'react'
import { EyeOff, Search } from 'lucide-react'
import type { CatalogAssetDetail, GlossaryTerm, SemanticViewMetadata, TagGroup, TagItem } from '@/api/client'
import { Card, CardContent, Input } from '@/components/ui'
import { GlossaryChip, GlossaryTermPicker, MultiTagPicker, SelectMenu, TagChip } from '@/components/ui/pickers'
import { SemanticViewPanel } from '@/components/asset-detail/semantic-view-panel'
import { maskedBadgeClass } from '@/lib/badges'
import { cn } from '@/lib/utils'

type AssetColumn = CatalogAssetDetail['columns'][number]
type AssetGlossaryLink = CatalogAssetDetail['glossary_terms'][number]
type PickerTerm = { id: string; name: string; status: string; slug: string }

interface SchemaColumnRowProps {
  column: AssetColumn
  descVal: string
  canEdit: boolean
  canWrite: boolean
  descExpanded: boolean
  onToggleDesc: (colName: string) => void
  onChangeDesc: (colName: string, value: string) => void
  colTerms: AssetGlossaryLink[]
  pendingTerms: { term_id: string; column_name: string }[]
  allTermsMap: Map<string, GlossaryTerm>
  termsForPicker: PickerTerm[]
  groups: TagGroup[]
  onAssignTag: (columnName: string | null, tag: { id: string; mutually_exclusive: boolean }) => void
  onUnassignTag: (columnName: string | null, tag: TagItem) => void
  onToggleGlossary: (termId: string, columnName: string) => void
}

const SchemaColumnRow = memo(function SchemaColumnRow({
  column: c,
  descVal,
  canEdit,
  canWrite,
  descExpanded,
  onToggleDesc,
  onChangeDesc,
  colTerms,
  pendingTerms,
  allTermsMap,
  termsForPicker,
  groups,
  onAssignTag,
  onUnassignTag,
  onToggleGlossary,
}: SchemaColumnRowProps) {
  const [showAllTags, setShowAllTags] = useState(false)
  const [showAllTerms, setShowAllTerms] = useState(false)
  const fullDesc = c.description ?? ''
  const isLong = fullDesc.length > 180
  const colTagItems: TagItem[] = (c.tags ?? []) as TagItem[]
  const colAssignedFqns = new Set(colTagItems.map((t) => t.fqn))
  const colLinkedIds = new Set([
    ...colTerms.map((t) => t.term_id),
    ...pendingTerms.map((g) => g.term_id),
  ])
  const visibleTags = showAllTags ? colTagItems : colTagItems.slice(0, 3)
  const visibleTerms = showAllTerms ? colTerms : colTerms.slice(0, 3)

  return (
    <tr className="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/70">
      <td className="px-4 py-2 text-slate-400">{c.ordinal_position ?? '—'}</td>
      <td className="px-4 py-2 font-mono text-xs">
        <span className="inline-flex items-center gap-1">
          <span>{c.name}</span>
          {c.is_primary_key && (
            <span title="Primary key" className="rounded border border-amber-300 bg-amber-50 px-1 py-0.5 text-[9px] font-semibold uppercase leading-none text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">PK</span>
          )}
          {c.is_foreign_key && (
            <span
              title={c.foreign_key_ref ? `References ${c.foreign_key_ref.database}.${c.foreign_key_ref.schema}.${c.foreign_key_ref.table}.${c.foreign_key_ref.column}` : 'Foreign key'}
              className="rounded border border-violet-300 bg-violet-50 px-1 py-0.5 text-[9px] font-semibold uppercase leading-none text-violet-800 dark:border-violet-800 dark:bg-violet-950/40 dark:text-violet-300"
            >FK</span>
          )}
          {c.is_masked && (
            <span
              title={c.masking_policies && c.masking_policies.length > 0 ? `Masked by ${c.masking_policies.join(', ')}` : 'Masked by Snowflake Masking Policy'}
              className={`inline-flex items-center gap-0.5 rounded border px-1 py-0.5 text-[9px] font-semibold uppercase leading-none ${maskedBadgeClass}`}
            >
              <EyeOff className="h-2.5 w-2.5" /> Masked
            </span>
          )}
        </span>
      </td>
      <td className="px-4 py-2 font-mono text-xs text-slate-500">{c.data_type || '—'}</td>
      <td className="px-4 py-2">
        {canEdit ? (
          <>
            <textarea
              value={descVal}
              onChange={(e) => onChangeDesc(c.name, e.target.value)}
              rows={descExpanded ? 6 : 2}
              placeholder="Add description…"
              className="w-full min-w-[180px] rounded border border-transparent bg-transparent px-1 py-0.5 text-xs hover:border-slate-200 focus:border-slate-300 focus:bg-white focus:outline-none dark:text-slate-300 dark:hover:border-slate-700 dark:focus:bg-slate-900"
            />
            {isLong && (
              <button
                type="button"
                onClick={() => onToggleDesc(c.name)}
                className="mt-0.5 text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
              >
                {descExpanded ? 'Show less' : 'Show more'}
              </button>
            )}
          </>
        ) : (
          <>
            <span className={cn('block whitespace-pre-wrap text-slate-600 dark:text-slate-300', !descExpanded && 'line-clamp-3')}>
              {c.description || '—'}
            </span>
            {isLong && (
              <button
                type="button"
                onClick={() => onToggleDesc(c.name)}
                className="mt-0.5 text-[11px] font-medium text-emerald-700 hover:underline dark:text-emerald-400"
              >
                {descExpanded ? 'Show less' : 'Show more'}
              </button>
            )}
          </>
        )}
      </td>
      <td className="px-4 py-2">
        <div className="flex flex-wrap items-center gap-1">
          {visibleTags.map((t) => (
            <TagChip key={`${t.fqn}-${t.source}`} tag={t} onRemove={canEdit ? () => onUnassignTag(c.name, t) : undefined} />
          ))}
          {colTagItems.length > 3 && !showAllTags && (
            canEdit ? (
              <MultiTagPicker
                groups={groups}
                assignedFqns={colAssignedFqns}
                canManage={canWrite}
                onAssign={(tag) => onAssignTag(c.name, { id: tag.id, mutually_exclusive: tag.mutually_exclusive })}
                onToggle={(tag) => {
                  const active = colTagItems.find((t) => t.fqn === tag.fqn)
                  if (active) onUnassignTag(c.name, active)
                }}
                trigger={
                  <button type="button" className="rounded-full border border-slate-200 px-1.5 py-0.5 text-[10px] font-medium text-slate-500 hover:border-slate-300 dark:border-slate-700">
                    +{colTagItems.length - 3} more
                  </button>
                }
              />
            ) : (
              <button
                type="button"
                onClick={() => setShowAllTags(true)}
                className="rounded-full border border-slate-200 px-1.5 py-0.5 text-[10px] font-medium text-slate-500 hover:border-slate-300 dark:border-slate-700"
              >
                +{colTagItems.length - 3} more
              </button>
            )
          )}
          {canEdit && (
            <MultiTagPicker
              groups={groups}
              assignedFqns={colAssignedFqns}
              canManage={canWrite}
              onAssign={(tag) => onAssignTag(c.name, { id: tag.id, mutually_exclusive: tag.mutually_exclusive })}
              onToggle={(tag) => {
                const active = colTagItems.find((t) => t.fqn === tag.fqn)
                if (active) onUnassignTag(c.name, active)
              }}
              trigger={
                <button type="button" className="inline-flex h-6 items-center rounded-full border border-dashed border-slate-300 px-2 text-[10px] font-medium text-slate-500 hover:border-emerald-400 hover:text-emerald-700 dark:border-slate-700 dark:text-slate-400">
                  + Tag
                </button>
              }
            />
          )}
        </div>
      </td>
      <td className="px-4 py-2">
        <div className="flex flex-wrap items-center gap-1">
          {visibleTerms.map((t) => (
            <GlossaryChip key={t.link_id} term={t} onRemove={canEdit ? () => onToggleGlossary(t.term_id, c.name) : undefined} />
          ))}
          {colTerms.length > 3 && !showAllTerms && (
            canEdit ? (
              <GlossaryTermPicker
                terms={termsForPicker}
                linkedIds={colLinkedIds}
                onPick={(tid) => onToggleGlossary(tid, c.name)}
                onUnpick={(tid) => onToggleGlossary(tid, c.name)}
                trigger={
                  <button type="button" className="rounded-full border border-slate-200 px-1.5 py-0.5 text-[10px] font-medium text-slate-500 hover:border-slate-300 dark:border-slate-700">
                    +{colTerms.length - 3} more
                  </button>
                }
              />
            ) : (
              <button
                type="button"
                onClick={() => setShowAllTerms(true)}
                className="rounded-full border border-slate-200 px-1.5 py-0.5 text-[10px] font-medium text-slate-500 hover:border-slate-300 dark:border-slate-700"
              >
                +{colTerms.length - 3} more
              </button>
            )
          )}
          {pendingTerms.map((g) => {
            const term = allTermsMap.get(g.term_id)
            return (
              <span key={`gt-${g.term_id}`} className="rounded-full border border-dashed border-emerald-400 px-1.5 py-0.5 text-[10px] text-emerald-700 dark:text-emerald-400">
                + {term?.name ?? g.term_id}
              </span>
            )
          })}
          {canEdit && (
            <GlossaryTermPicker
              terms={termsForPicker}
              linkedIds={colLinkedIds}
              onPick={(tid) => onToggleGlossary(tid, c.name)}
              onUnpick={(tid) => onToggleGlossary(tid, c.name)}
            />
          )}
        </div>
      </td>
    </tr>
  )
})

export function SchemaTab({
  assetType,
  semanticView,
  totalColumns,
  filteredColumns,
  columnSearch,
  onColumnSearchChange,
  columnSort,
  onColumnSortChange,
  columnDescEdits,
  expandedDesc,
  onToggleDesc,
  onChangeDesc,
  canEdit,
  canWrite,
  linkedTerms,
  glossaryAdd,
  allTermsMap,
  termsForPicker,
  groups,
  onAssignTag,
  onUnassignTag,
  onToggleGlossary,
}: {
  assetType: string
  semanticView?: SemanticViewMetadata | null
  totalColumns: number
  filteredColumns: AssetColumn[]
  columnSearch: string
  onColumnSearchChange: (v: string) => void
  columnSort: 'ordinal' | 'name' | 'type'
  onColumnSortChange: (v: 'ordinal' | 'name' | 'type') => void
  columnDescEdits: Record<string, string>
  expandedDesc: Record<string, boolean>
  onToggleDesc: (colName: string) => void
  onChangeDesc: (colName: string, value: string) => void
  canEdit: boolean
  canWrite: boolean
  linkedTerms: AssetGlossaryLink[]
  glossaryAdd: { term_id: string; column_name: string }[]
  allTermsMap: Map<string, GlossaryTerm>
  termsForPicker: PickerTerm[]
  groups: TagGroup[]
  onAssignTag: (columnName: string | null, tag: { id: string; mutually_exclusive: boolean }) => void
  onUnassignTag: (columnName: string | null, tag: TagItem) => void
  onToggleGlossary: (termId: string, columnName: string) => void
}) {
  return (
    <div className="space-y-4">
      {assetType === 'semantic_view' && semanticView && (
        <SemanticViewPanel semanticView={semanticView} />
      )}
      <Card>
        <CardContent className="p-0">
          <div className="flex flex-col gap-3 border-b border-slate-100 p-3 sm:flex-row sm:items-center dark:border-slate-800">
            <div className="relative min-w-[200px] flex-1">
              <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
              <Input value={columnSearch} onChange={(e) => onColumnSearchChange(e.target.value)} placeholder="Search columns…" className="h-10 pl-9 text-sm" />
            </div>
            <SelectMenu
              value={columnSort}
              onValueChange={(v) => onColumnSortChange(v as 'ordinal' | 'name' | 'type')}
              ariaLabel="Sort columns"
              size="md"
              className="w-[160px]"
              options={[
                { value: 'ordinal', label: 'Sort: Ordinal' },
                { value: 'name', label: 'Sort: Name' },
                { value: 'type', label: 'Sort: Type' },
              ]}
            />
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-slate-200 bg-slate-50 text-left text-xs uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                <tr>
                  <th className="px-4 py-2.5 font-medium">#</th>
                  <th className="px-4 py-2.5 font-medium">Column</th>
                  <th className="px-4 py-2.5 font-medium">Type</th>
                  <th className="px-4 py-2.5 font-medium">Description</th>
                  <th className="px-4 py-2.5 font-medium">Tags</th>
                  <th className="px-4 py-2.5 font-medium">Glossary Terms</th>
                </tr>
              </thead>
              <tbody>
                {filteredColumns.length === 0 && (
                  <tr>
                    <td colSpan={6} className="px-4 py-8 text-center text-slate-500">
                      {totalColumns === 0 ? 'No columns recorded.' : 'No columns match your search.'}
                    </td>
                  </tr>
                )}
                {filteredColumns.map((c) => (
                  <SchemaColumnRow
                    key={c.id}
                    column={c}
                    descVal={columnDescEdits[c.name] ?? c.description}
                    canEdit={canEdit}
                    canWrite={canWrite}
                    descExpanded={Boolean(expandedDesc[c.name])}
                    onToggleDesc={onToggleDesc}
                    onChangeDesc={onChangeDesc}
                    colTerms={linkedTerms.filter((t) => t.column_name === c.name)}
                    pendingTerms={glossaryAdd.filter((g) => g.column_name === c.name)}
                    allTermsMap={allTermsMap}
                    termsForPicker={termsForPicker}
                    groups={groups}
                    onAssignTag={onAssignTag}
                    onUnassignTag={onUnassignTag}
                    onToggleGlossary={onToggleGlossary}
                  />
                ))}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
    </div>
  )
}
