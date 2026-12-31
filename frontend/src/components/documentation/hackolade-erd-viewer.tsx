import { memo, useCallback, useEffect, useMemo, useState } from 'react'
import {
  Background,
  Controls,
  Handle,
  MarkerType,
  MiniMap,
  Position,
  ReactFlow,
  ReactFlowProvider,
  useEdgesState,
  useNodesState,
  useReactFlow,
  type Edge,
  type Node,
  type NodeProps,
} from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import dagre from '@dagrejs/dagre'
import {
  ExternalLink,
  KeyRound,
  Layers,
  Link2,
  Maximize2,
  Search,
  Table2,
  X,
} from 'lucide-react'
import { Link } from 'react-router-dom'
import { Badge, Button } from '@/components/ui'
import { SelectMenu } from '@/components/ui/pickers'
import { cn } from '@/lib/utils'
import type {
  HackoladeBucket,
  HackoladeEntity,
  HackoladeERDModel,
  HackoladeRelationship,
} from './types'

interface ErdNodeData extends Record<string, unknown> {
  entity: HackoladeEntity
  bucketColor?: string
  showAllColumns: boolean
  dimmed: boolean
  highlighted: boolean
  searchQuery: string
  onSelect: (id: string) => void
}

type ErdFlowNode = Node<ErdNodeData, 'erdEntity'>

const CARD_W = 290
const HEADER_H = 52
const COL_H = 24
const MAX_VISIBLE_COLS = 14

const ErdEntityNode = memo(function ErdEntityNode({ data, selected }: NodeProps<ErdFlowNode>) {
  const { entity, bucketColor, showAllColumns, dimmed, highlighted, searchQuery, onSelect } = data
  const q = searchQuery.trim().toLowerCase()

  const visibleCols = useMemo(() => {
    if (showAllColumns) return entity.columns.slice(0, MAX_VISIBLE_COLS)
    const keys = entity.columns.filter((c) => c.is_pk || c.is_fk)
    if (keys.length > 0) return keys.slice(0, MAX_VISIBLE_COLS)
    return entity.columns.slice(0, 6)
  }, [entity.columns, showAllColumns])

  const hiddenCount = Math.max(0, entity.columns.length - visibleCols.length)

  return (
    <div
      onClick={() => onSelect(entity.id)}
      style={{ width: CARD_W }}
      className={cn(
        'cursor-pointer overflow-hidden rounded-xl border bg-white text-left shadow-sm transition-all dark:bg-slate-900',
        selected
          ? 'border-emerald-500 ring-2 ring-emerald-500/40'
          : highlighted
            ? 'border-amber-400 ring-2 ring-amber-400/50'
            : 'border-slate-200 hover:border-slate-300 dark:border-slate-700 dark:hover:border-slate-600',
        dimmed ? 'opacity-30' : 'opacity-100',
      )}
    >
      <Handle type="target" position={Position.Left} className="!h-2.5 !w-2.5 !bg-slate-400" />
      <Handle type="source" position={Position.Right} className="!h-2.5 !w-2.5 !bg-emerald-500" />

      {/* Accent header bar from Hackolade bucket color */}
      <div
        className="h-1.5 w-full"
        style={{ backgroundColor: bucketColor || '#10b981' }}
      />
      <div className="border-b border-slate-100 bg-slate-50/80 px-3 py-2 dark:border-slate-800 dark:bg-slate-900/90">
        <div className="flex items-center justify-between gap-1.5">
          <div className="flex min-w-0 items-center gap-1.5">
            <Table2 className="h-3.5 w-3.5 shrink-0 text-slate-500" />
            <span className="truncate font-mono text-xs font-semibold text-slate-900 dark:text-slate-100" title={entity.name}>
              {entity.name}
            </span>
          </div>
          <span className="shrink-0 rounded bg-slate-200/70 px-1.5 py-0.5 text-[9px] font-medium tabular-nums text-slate-600 dark:bg-slate-800 dark:text-slate-300">
            {entity.columns.length}
          </span>
        </div>
        {entity.bucket_name && (
          <div className="mt-1 flex items-center gap-1">
            <span
              className="inline-block h-2 w-2 rounded-full"
              style={{ backgroundColor: bucketColor || '#10b981' }}
            />
            <span className="truncate text-[10px] text-slate-500 dark:text-slate-400">
              {entity.bucket_name}
            </span>
          </div>
        )}
      </div>

      {/* Columns */}
      <div className="divide-y divide-slate-100 dark:divide-slate-800/60">
        {visibleCols.map((col) => {
          const colHit = q !== '' && col.name.toLowerCase().includes(q)
          return (
            <div
              key={col.id || col.name}
              className={cn(
                'flex items-center justify-between gap-2 px-3 py-1 text-[11px]',
                colHit && 'bg-amber-50 dark:bg-amber-950/40',
              )}
            >
              <div className="flex min-w-0 items-center gap-1">
                {col.is_pk && (
                  <span title="Primary Key" className="inline-flex shrink-0 items-center rounded bg-amber-100 px-1 text-[9px] font-bold text-amber-800 dark:bg-amber-900/60 dark:text-amber-300">
                    PK
                  </span>
                )}
                {col.is_fk && (
                  <span title="Foreign / Relationship Key" className="inline-flex shrink-0 items-center rounded bg-sky-100 px-1 text-[9px] font-bold text-sky-800 dark:bg-sky-900/60 dark:text-sky-300">
                    FK
                  </span>
                )}
                <span className="truncate font-mono text-slate-800 dark:text-slate-200" title={col.name}>
                  {col.name}
                </span>
                {col.is_required && !col.is_pk && (
                  <span title="Not Null" className="text-[10px] font-bold text-rose-500">*</span>
                )}
              </div>
              <span className="shrink-0 font-mono text-[10px] text-slate-400">
                {col.data_type}
              </span>
            </div>
          )
        })}
        {hiddenCount > 0 && (
          <div className="bg-slate-50/60 px-3 py-1 text-center text-[10px] text-slate-500 dark:bg-slate-900/50">
            +{hiddenCount} more column{hiddenCount === 1 ? '' : 's'} (click table to inspect)
          </div>
        )}
      </div>
    </div>
  )
})

const nodeTypes = { erdEntity: ErdEntityNode }

function computeErdLayout(
  entities: HackoladeEntity[],
  relationships: HackoladeRelationship[],
  showAllColumns: boolean,
): Map<string, { x: number; y: number }> {
  const g = new dagre.graphlib.Graph()
  g.setDefaultEdgeLabel(() => ({}))
  g.setGraph({ rankdir: 'LR', nodesep: 48, ranksep: 130, marginx: 24, marginy: 24 })

  for (const ent of entities) {
    const colCount = showAllColumns
      ? Math.min(ent.columns.length, MAX_VISIBLE_COLS)
      : Math.min(Math.max(ent.columns.filter((c) => c.is_pk || c.is_fk).length, 4), MAX_VISIBLE_COLS)
    const h = HEADER_H + colCount * COL_H + 34
    g.setNode(ent.id, { width: CARD_W, height: h })
  }

  const seenEdge = new Set<string>()
  for (const rel of relationships) {
    const pair = `${rel.parent_entity_id}->${rel.child_entity_id}`
    if (seenEdge.has(pair)) continue
    seenEdge.add(pair)
    if (g.hasNode(rel.parent_entity_id) && g.hasNode(rel.child_entity_id)) {
      g.setEdge(rel.parent_entity_id, rel.child_entity_id)
    }
  }

  dagre.layout(g)
  const positions = new Map<string, { x: number; y: number }>()
  for (const ent of entities) {
    const n = g.node(ent.id)
    if (n) {
      positions.set(ent.id, { x: n.x - n.width / 2, y: n.y - n.height / 2 })
    }
  }
  return positions
}

function cardinalityLabel(rel: HackoladeRelationship): string {
  const p = rel.parent_cardinality || '1'
  const c = rel.child_cardinality || '0..n'
  return `${p} : ${c}`
}

export interface HackoladeErdViewerProps {
  model: HackoladeERDModel
  knownAssets?: Array<{ name: string; fqn: string }>
}

function HackoladeErdCanvas({ model, knownAssets = [] }: HackoladeErdViewerProps) {
  const { fitView } = useReactFlow()
  const [selectedViewId, setSelectedViewId] = useState<string>('__all__')
  const [selectedBucketId, setSelectedBucketId] = useState<string>('__all__')
  const [search, setSearch] = useState('')
  const [showAllColumns, setShowAllColumns] = useState(false)
  const [selectedEntityId, setSelectedEntityId] = useState<string | null>(null)
  const [selectedRelId, setSelectedRelId] = useState<string | null>(null)
  const [inspectorColSearch, setInspectorColSearch] = useState('')

  const bucketById = useMemo(() => {
    const m = new Map<string, HackoladeBucket>()
    for (const b of model.buckets ?? []) m.set(b.id, b)
    return m
  }, [model.buckets])

  const assetFqnByName = useMemo(() => {
    const m = new Map<string, string>()
    for (const a of knownAssets) {
      if (a.name && a.fqn) m.set(a.name.trim().toLowerCase(), a.fqn)
    }
    return m
  }, [knownAssets])

  const visibleEntities = useMemo(() => {
    let list = model.entities ?? []
    if (selectedViewId !== '__all__') {
      const vw = (model.diagram_views ?? []).find((v) => v.id === selectedViewId)
      if (vw) {
        const allow = new Set(vw.entity_ids)
        list = list.filter((e) => allow.has(e.id))
      }
    }
    if (selectedBucketId !== '__all__') {
      list = list.filter((e) => e.bucket_id === selectedBucketId)
    }
    return list
  }, [model.entities, model.diagram_views, selectedViewId, selectedBucketId])

  const visibleEntityIds = useMemo(() => new Set(visibleEntities.map((e) => e.id)), [visibleEntities])

  const visibleRels = useMemo(
    () =>
      (model.relationships ?? []).filter(
        (r) => visibleEntityIds.has(r.parent_entity_id) && visibleEntityIds.has(r.child_entity_id),
      ),
    [model.relationships, visibleEntityIds],
  )

  // Connected neighbor highlight when an entity or relationship is selected.
  const activeNeighborIds = useMemo(() => {
    if (selectedRelId) {
      const rel = visibleRels.find((r) => r.id === selectedRelId)
      return rel ? new Set([rel.parent_entity_id, rel.child_entity_id]) : null
    }
    if (!selectedEntityId) return null
    const set = new Set<string>([selectedEntityId])
    for (const r of visibleRels) {
      if (r.parent_entity_id === selectedEntityId) set.add(r.child_entity_id)
      if (r.child_entity_id === selectedEntityId) set.add(r.parent_entity_id)
    }
    return set
  }, [selectedEntityId, selectedRelId, visibleRels])

  const layoutPositions = useMemo(
    () => computeErdLayout(visibleEntities, visibleRels, showAllColumns),
    [visibleEntities, visibleRels, showAllColumns],
  )

  const handleSelectEntity = useCallback((id: string) => {
    setSelectedRelId(null)
    setSelectedEntityId((prev) => (prev === id ? null : id))
    setInspectorColSearch('')
  }, [])

  const initialNodes: ErdFlowNode[] = useMemo(() => {
    const q = search.trim().toLowerCase()
    return visibleEntities.map((ent) => {
      const pos = layoutPositions.get(ent.id) ?? { x: 0, y: 0 }
      const bucket = ent.bucket_id ? bucketById.get(ent.bucket_id) : undefined
      const match =
        q !== '' &&
        (ent.name.toLowerCase().includes(q) || ent.columns.some((c) => c.name.toLowerCase().includes(q)))
      const dimmed = activeNeighborIds !== null && !activeNeighborIds.has(ent.id)
      return {
        id: ent.id,
        type: 'erdEntity',
        position: pos,
        selected: ent.id === selectedEntityId,
        data: {
          entity: ent,
          bucketColor: bucket?.color,
          showAllColumns,
          dimmed,
          highlighted: match,
          searchQuery: search,
          onSelect: handleSelectEntity,
        },
      }
    })
  }, [visibleEntities, layoutPositions, bucketById, showAllColumns, activeNeighborIds, selectedEntityId, search, handleSelectEntity])

  const initialEdges: Edge[] = useMemo(() => {
    return visibleRels.map((rel) => {
      const isActive =
        selectedRelId === rel.id ||
        (selectedEntityId !== null && (rel.parent_entity_id === selectedEntityId || rel.child_entity_id === selectedEntityId))
      const dimmed = (selectedRelId !== null || selectedEntityId !== null) && !isActive
      const stroke = isActive ? '#059669' : rel.is_logical ? '#0284c7' : '#475569'
      return {
        id: rel.id,
        source: rel.parent_entity_id,
        target: rel.child_entity_id,
        type: 'smoothstep',
        animated: isActive,
        label: cardinalityLabel(rel),
        labelStyle: { fontSize: 10, fontWeight: 600, fill: stroke },
        labelBgStyle: { fill: '#ffffff', fillOpacity: 0.92 },
        labelBgPadding: [4, 2] as [number, number],
        labelBgBorderRadius: 4,
        style: {
          stroke,
          strokeWidth: isActive ? 2.2 : 1.5,
          strokeDasharray: rel.is_logical ? '5 4' : undefined,
          opacity: dimmed ? 0.2 : 1,
        },
        markerEnd: {
          type: MarkerType.ArrowClosed,
          width: 14,
          height: 14,
          color: stroke,
        },
      }
    })
  }, [visibleRels, selectedEntityId, selectedRelId])

  const [nodes, setNodes, onNodesChange] = useNodesState<ErdFlowNode>(initialNodes)
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>(initialEdges)

  useEffect(() => {
    setNodes(initialNodes)
  }, [initialNodes, setNodes])

  useEffect(() => {
    setEdges(initialEdges)
  }, [initialEdges, setEdges])

  useEffect(() => {
    const t = window.setTimeout(() => {
      void fitView({ padding: 0.14, duration: 250 })
    }, 60)
    return () => window.clearTimeout(t)
  }, [selectedViewId, selectedBucketId, showAllColumns, fitView])

  const selectedEntity = useMemo(
    () => (selectedEntityId ? visibleEntities.find((e) => e.id === selectedEntityId) ?? null : null),
    [selectedEntityId, visibleEntities],
  )
  const selectedRel = useMemo(
    () => (selectedRelId ? visibleRels.find((r) => r.id === selectedRelId) ?? null : null),
    [selectedRelId, visibleRels],
  )

  const viewOptions = useMemo(
    () => [
      { value: '__all__', label: `All Entities (${(model.entities ?? []).length})` },
      ...(model.diagram_views ?? []).map((v) => ({
        value: v.id,
        label: `${v.name} (${v.entity_ids.length})`,
      })),
    ],
    [model.entities, model.diagram_views],
  )

  const filteredInspectorCols = useMemo(() => {
    if (!selectedEntity) return []
    const q = inspectorColSearch.trim().toLowerCase()
    if (!q) return selectedEntity.columns
    return selectedEntity.columns.filter(
      (c) => c.name.toLowerCase().includes(q) || (c.description ?? '').toLowerCase().includes(q),
    )
  }, [selectedEntity, inspectorColSearch])

  return (
    <div className="space-y-3">
      {/* Control toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-200 bg-slate-50/70 px-3 py-2 dark:border-slate-800 dark:bg-slate-900/60">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="secondary" className="font-mono text-[11px]">
            {model.model_name}
          </Badge>
          {model.db_vendor && (
            <Badge variant="outline" className="text-[10px]">
              {model.db_vendor}{model.methodology ? ` · ${model.methodology}` : ''}
            </Badge>
          )}
          <span className="text-xs text-slate-500">
            {visibleEntities.length} entities · {visibleRels.length} relationships
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {(model.diagram_views ?? []).length > 0 && (
            <div className="w-48">
              <SelectMenu
                value={selectedViewId}
                onValueChange={setSelectedViewId}
                options={viewOptions}
                ariaLabel="Select Hackolade diagram view"
                className="h-8 text-xs"
              />
            </div>
          )}

          <div className="relative w-44">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Find table or column…"
              aria-label="Search ER diagram"
              className="h-8 w-full rounded-md border border-slate-200 bg-white pl-8 pr-2 text-xs text-slate-800 placeholder:text-slate-400 focus:border-emerald-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          </div>

          <Button
            size="sm"
            variant={showAllColumns ? 'default' : 'outline'}
            onClick={() => setShowAllColumns((v) => !v)}
            className="h-8 text-xs"
          >
            <Layers className="h-3.5 w-3.5" /> {showAllColumns ? 'All Columns' : 'Keys Only'}
          </Button>
          <Button
            size="sm"
            variant="outline"
            onClick={() => void fitView({ padding: 0.14, duration: 250 })}
            className="h-8 text-xs"
            title="Fit diagram to viewport"
          >
            <Maximize2 className="h-3.5 w-3.5" /> Fit
          </Button>
        </div>
      </div>

      {/* Bucket filter pills + legend */}
      {(model.buckets ?? []).length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[11px] font-medium text-slate-400">Clusters:</span>
            <button
              type="button"
              onClick={() => setSelectedBucketId('__all__')}
              className={cn(
                'rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors',
                selectedBucketId === '__all__'
                  ? 'border-emerald-600 bg-emerald-50 text-emerald-800 dark:border-emerald-500 dark:bg-emerald-950/40 dark:text-emerald-300'
                  : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300',
              )}
            >
              All
            </button>
            {model.buckets.map((b) => (
              <button
                key={b.id}
                type="button"
                onClick={() => setSelectedBucketId((prev) => (prev === b.id ? '__all__' : b.id))}
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors',
                  selectedBucketId === b.id
                    ? 'border-emerald-600 bg-emerald-50 text-emerald-800 dark:border-emerald-500 dark:bg-emerald-950/40 dark:text-emerald-300'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300',
                )}
              >
                <span className="h-2 w-2 rounded-full" style={{ backgroundColor: b.color || '#10b981' }} />
                {b.name}
              </button>
            ))}
          </div>

          <div className="flex items-center gap-3 text-[11px] text-slate-500">
            <span className="inline-flex items-center gap-1.5">
              <span className="inline-block h-0.5 w-4 bg-slate-600" /> Physical FK
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span className="inline-block h-0.5 w-4 border-t-2 border-dashed border-sky-600" /> Logical Association
            </span>
          </div>
        </div>
      )}

      {/* Main Canvas + optional Inspector */}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-12">
        <div
          className={cn(
            'relative h-[620px] overflow-hidden rounded-xl border border-slate-200 bg-slate-50 dark:border-slate-800 dark:bg-slate-950',
            selectedEntity || selectedRel ? 'xl:col-span-8' : 'xl:col-span-12',
          )}
        >
          <ReactFlow
            nodes={nodes}
            edges={edges}
            nodeTypes={nodeTypes}
            onNodesChange={onNodesChange}
            onEdgesChange={onEdgesChange}
            onEdgeClick={(_ev, edge) => {
              setSelectedEntityId(null)
              setSelectedRelId((prev) => (prev === edge.id ? null : edge.id))
            }}
            onPaneClick={() => {
              setSelectedEntityId(null)
              setSelectedRelId(null)
            }}
            fitView
            minZoom={0.15}
            maxZoom={1.6}
          >
            <Background gap={18} size={1} />
            <Controls showInteractive={false} />
            <MiniMap pannable zoomable className="!bg-white/90 dark:!bg-slate-900/90" />
          </ReactFlow>
        </div>

        {/* Entity Inspector */}
        {selectedEntity && (
          <div className="flex h-[620px] flex-col overflow-hidden rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 xl:col-span-4">
            <div className="flex items-start justify-between gap-2 border-b border-slate-200 px-4 py-3 dark:border-slate-800">
              <div className="min-w-0">
                <div className="flex items-center gap-1.5">
                  <Table2 className="h-4 w-4 shrink-0 text-emerald-600" />
                  <span className="truncate font-mono text-sm font-semibold text-slate-900 dark:text-slate-100">
                    {selectedEntity.name}
                  </span>
                </div>
                {selectedEntity.bucket_name && (
                  <div className="mt-1">
                    <Badge variant="secondary" className="text-[10px]">{selectedEntity.bucket_name}</Badge>
                  </div>
                )}
              </div>
              <button
                type="button"
                onClick={() => setSelectedEntityId(null)}
                aria-label="Close inspector"
                className="rounded p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-600 dark:hover:bg-slate-800"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="flex-1 space-y-3 overflow-y-auto p-4 text-xs">
              {selectedEntity.description && (
                <p className="leading-relaxed text-slate-600 dark:text-slate-300">
                  {selectedEntity.description}
                </p>
              )}

              {assetFqnByName.get(selectedEntity.name.trim().toLowerCase()) && (
                <Link
                  to={`/table/${encodeURIComponent(assetFqnByName.get(selectedEntity.name.trim().toLowerCase())!)}/schema`}
                  className="inline-flex items-center gap-1 text-xs font-medium text-emerald-700 hover:underline dark:text-emerald-400"
                >
                  <ExternalLink className="h-3.5 w-3.5" /> Open in Catalog
                </Link>
              )}

              <div className="space-y-2 border-t border-slate-100 pt-3 dark:border-slate-800">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-semibold text-slate-700 dark:text-slate-200">
                    Columns ({selectedEntity.columns.length})
                  </span>
                </div>
                <input
                  type="text"
                  value={inspectorColSearch}
                  onChange={(e) => setInspectorColSearch(e.target.value)}
                  placeholder="Filter columns…"
                  className="h-7 w-full rounded border border-slate-200 bg-slate-50 px-2 text-xs focus:border-emerald-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950"
                />
                <div className="divide-y divide-slate-100 dark:divide-slate-800/70">
                  {filteredInspectorCols.map((c) => (
                    <div key={c.id || c.name} className="space-y-0.5 py-2">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-1">
                          {c.is_pk && <KeyRound className="h-3 w-3 shrink-0 text-amber-600" />}
                          {c.is_fk && <Link2 className="h-3 w-3 shrink-0 text-sky-600" />}
                          <span className="truncate font-mono font-medium text-slate-900 dark:text-slate-100">
                            {c.name}
                          </span>
                        </div>
                        <span className="shrink-0 font-mono text-[10px] text-slate-400">
                          {c.data_type}
                        </span>
                      </div>
                      <div className="flex flex-wrap gap-1">
                        {c.is_pk && <Badge variant="outline" className="!px-1 !py-0 !text-[9px] border-amber-300 text-amber-700">PK</Badge>}
                        {c.is_fk && <Badge variant="outline" className="!px-1 !py-0 !text-[9px] border-sky-300 text-sky-700">FK</Badge>}
                        {c.is_required && <Badge variant="outline" className="!px-1 !py-0 !text-[9px]">NOT NULL</Badge>}
                        {c.is_unique && <Badge variant="outline" className="!px-1 !py-0 !text-[9px]">UNIQUE</Badge>}
                      </div>
                      {c.description && (
                        <p className="text-[11px] leading-snug text-slate-500 dark:text-slate-400">
                          {c.description}
                        </p>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            </div>
          </div>
        )}

        {/* Relationship Inspector */}
        {selectedRel && (
          <div className="flex h-[620px] flex-col overflow-hidden rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 xl:col-span-4">
            <div className="flex items-start justify-between gap-2 border-b border-slate-200 px-4 py-3 dark:border-slate-800">
              <div className="min-w-0">
                <div className="flex items-center gap-1.5">
                  <Link2 className="h-4 w-4 shrink-0 text-sky-600" />
                  <span className="break-all font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">
                    {selectedRel.name}
                  </span>
                </div>
                <div className="mt-1 flex flex-wrap gap-1.5">
                  <Badge variant="secondary" className="text-[10px]">
                    {selectedRel.is_logical ? 'Logical Association' : 'Foreign Key'}
                  </Badge>
                  <Badge variant="outline" className="font-mono text-[10px]">
                    {cardinalityLabel(selectedRel)}
                  </Badge>
                </div>
              </div>
              <button
                type="button"
                onClick={() => setSelectedRelId(null)}
                aria-label="Close inspector"
                className="rounded p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-600 dark:hover:bg-slate-800"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-4 overflow-y-auto p-4 text-xs">
              <div className="space-y-2 rounded-lg border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-slate-950/60">
                <div>
                  <div className="text-[10px] uppercase tracking-wider text-slate-400">Parent ({selectedRel.parent_cardinality || '1'})</div>
                  <div className="mt-0.5 font-mono font-semibold text-slate-800 dark:text-slate-100">
                    {selectedRel.parent_entity_name}
                  </div>
                  {selectedRel.parent_columns.length > 0 && (
                    <div className="font-mono text-[11px] text-emerald-700 dark:text-emerald-400">
                      {selectedRel.parent_columns.join(', ')}
                    </div>
                  )}
                </div>
                <div className="border-t border-slate-200 pt-2 dark:border-slate-800">
                  <div className="text-[10px] uppercase tracking-wider text-slate-400">Child ({selectedRel.child_cardinality || '0..n'})</div>
                  <div className="mt-0.5 font-mono font-semibold text-slate-800 dark:text-slate-100">
                    {selectedRel.child_entity_name}
                  </div>
                  {selectedRel.child_columns.length > 0 && (
                    <div className="font-mono text-[11px] text-sky-700 dark:text-sky-400">
                      {selectedRel.child_columns.join(', ')}
                    </div>
                  )}
                </div>
              </div>

              {selectedRel.description ? (
                <div className="space-y-1">
                  <div className="font-semibold text-slate-700 dark:text-slate-200">Description</div>
                  <p className="leading-relaxed text-slate-600 dark:text-slate-300">
                    {selectedRel.description}
                  </p>
                </div>
              ) : (
                <p className="italic text-slate-400">No description recorded on this relationship.</p>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}

export default function HackoladeErdViewer(props: HackoladeErdViewerProps) {
  return (
    <ReactFlowProvider>
      <HackoladeErdCanvas {...props} />
    </ReactFlowProvider>
  )
}
