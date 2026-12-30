import { useCallback, useEffect, useMemo, useState } from 'react'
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
import { ArrowLeft, ArrowRight, ChevronDown, ChevronUp, GitBranch, Info, Search, X } from 'lucide-react'
import { Link } from 'react-router-dom'
import type { ImpactSummary, LineageGraph, GraphNode, ImpactedAsset } from '@/api/client'
import { SelectMenu } from '@/components/ui/pickers'
import { Badge, Button } from '@/components/ui'
import { PlatformIcon, platformLabel } from '@/components/platform-icon'
import { certificationBadgeClass, domainBadgeClass, edgeSourceBadgeClass, edgeSourceLabel, piiBadgeClass, tierBadgeClass, typeBadgeClass } from '@/lib/badges'

// ----------------------------------------------------------------------------
// Graph model
// ----------------------------------------------------------------------------

interface FlowAssetNodeData extends Record<string, unknown> {
  asset: GraphNode
  expanded: boolean
  columnMode: boolean
  selectedColumn: string | null
  traceNodes: Set<string> | null // null = no trace active
  traceColumns: Set<string> | null
  searchQuery: string
  onToggleExpand: (id: string) => void
  onSelectNode: (id: string) => void
  onSelectColumn: (id: string, col: string) => void
  highlightColumns: Set<string>
}

type FlowNode = Node<FlowAssetNodeData, 'asset'>

const NODE_W = 320
const HEADER_H = 96
const ROW_H = 30

function colKey(node: string, col: string) { return `${node}::${col}` }

function assetAddressPath(asset: GraphNode): string {
  const parts = [asset.service_name, asset.database_name, asset.schema_name].filter(
    (p): p is string => Boolean(p && p.trim()),
  )
  if (parts.length > 0) return parts.join(' > ')
  const segs = (asset.asset_key || '').split('.').filter(Boolean)
  return segs.length >= 4 ? segs.slice(0, 3).join(' > ') : asset.asset_key
}

function AssetNode({ data, selected }: NodeProps<FlowNode>) {
  const { asset, expanded, columnMode, selectedColumn, traceNodes, traceColumns, searchQuery, onToggleExpand, onSelectNode, onSelectColumn, highlightColumns } = data
  const dim = traceNodes !== null && !traceNodes.has(asset.id)
  const showColumns = expanded || columnMode
  const q = searchQuery.trim().toLowerCase()
  const matchNode = q !== '' && (asset.name.toLowerCase().includes(q) || asset.asset_key.toLowerCase().includes(q))
  const matchColumnCount = q ? asset.columns.filter((c) => c.name.toLowerCase().includes(q)).length : 0
  const addressPath = assetAddressPath(asset)
  const hasDbtOrigin = (asset.source_origin ?? []).some((o) => o.toLowerCase() === 'dbt') && (asset.platform ?? '').toLowerCase() !== 'dbt'
  return (
    <div
      className={`rounded-xl border bg-white text-left shadow-sm transition-opacity dark:bg-slate-900 ${
        selected ? 'border-emerald-500 ring-2 ring-emerald-500/40' : 'border-slate-200 dark:border-slate-700'
      } ${dim ? 'opacity-35' : ''} ${matchNode ? 'ring-2 ring-amber-400' : ''}`}
      style={{ width: NODE_W }}
    >
      {/* Target handle (left, input) */}
      {!columnMode && <Handle type="target" position={Position.Left} className="!h-3 !w-3 !bg-slate-400" />}
      <button
        type="button"
        onClick={() => onSelectNode(asset.id)}
        className="flex w-full items-center gap-2 px-3 py-2 text-left"
        style={{ minHeight: HEADER_H }}
      >
        <div className="min-w-0 flex-1">
          <div className="flex items-center justify-between gap-2">
            <span className="inline-flex min-w-0 items-center gap-1.5 text-[10px] font-medium text-slate-500 dark:text-slate-400">
              <PlatformIcon platform={asset.platform} className="h-3.5 w-3.5" />
              <span className="truncate">{platformLabel(asset.platform)}</span>
              {hasDbtOrigin && (
                <span className="inline-flex items-center gap-0.5 rounded bg-sky-50 px-1 py-0 text-[9px] font-medium text-sky-700 dark:bg-sky-950/50 dark:text-sky-300">
                  <PlatformIcon platform="dbt" className="h-2.5 w-2.5" />
                  dbt
                </span>
              )}
            </span>
            {asset.is_stub && (
              <Badge variant="palette" className="border-amber-200 bg-amber-50 !px-1.5 !py-0 !text-[9px] text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
                stub
              </Badge>
            )}
          </div>
          <div className="mt-0.5 flex items-center gap-1.5">
            <span title={asset.name} className={`truncate text-sm font-semibold ${asset.name.includes('_') ? 'font-mono' : ''}`}>{asset.name}</span>
          </div>
          <div title={addressPath} className="mt-0.5 truncate font-mono text-[10px] text-slate-500 dark:text-slate-400">
            {addressPath}
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-1">
            <Badge variant="palette" className={`${typeBadgeClass(asset.asset_type)} !px-1.5 !py-0 !text-[10px]`}>{asset.asset_type}</Badge>
            {asset.domain_slug && <Badge variant="palette" className={`${domainBadgeClass(asset.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>{asset.domain_name || asset.domain_slug}</Badge>}
            {asset.has_pii && <Badge variant="palette" className={`${piiBadgeClass} !px-1.5 !py-0 !text-[10px]`}>PII</Badge>}
            {asset.certification_status && asset.certification_status !== 'none' && (
              <Badge variant="palette" className={`${certificationBadgeClass(asset.certification_status)} !px-1.5 !py-0 !text-[10px]`}>{asset.certification_status}</Badge>
            )}
            {asset.tier && <Badge variant="palette" className={`${tierBadgeClass(asset.tier)} !px-1.5 !py-0 !text-[10px]`}>{asset.tier}</Badge>}
          </div>
        </div>
      </button>
      <button
        type="button"
        onClick={() => onToggleExpand(asset.id)}
        className="flex w-full items-center justify-between border-t border-slate-100 px-3 text-xs font-medium text-slate-500 hover:bg-slate-50 dark:border-slate-800 dark:hover:bg-slate-800"
        style={{ height: 32 }}
      >
        <span>
          {asset.columns.length} Attributes
          {q && matchColumnCount > 0 ? ` · ${matchColumnCount} match` : ''}
        </span>
        {showColumns ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
      </button>
      {showColumns && (
        <ul className="border-t border-slate-100 dark:border-slate-800">
          {asset.columns.map((c) => {
            const key = colKey(asset.id, c.name)
            const isSelected = selectedColumn === c.name
            const onPath = traceColumns !== null && traceColumns.has(key)
            const isMatch = q !== '' && c.name.toLowerCase().includes(q)
            const tone = q ? (isMatch ? 'font-semibold text-slate-900 dark:text-slate-100' : 'text-slate-400') : onPath ? 'font-semibold text-slate-900 dark:text-slate-100' : 'text-slate-600 dark:text-slate-300'
            return (
              <li key={c.name} className="relative" style={{ height: ROW_H }}>
                {columnMode && (
                  <Handle
                    type="target"
                    position={Position.Left}
                    id={`in-${asset.id}-${c.name}`}
                    className="!z-20 !h-2.5 !w-2.5 !bg-emerald-500"
                    style={{ top: '50%' }}
                  />
                )}
                {columnMode && (
                  <Handle
                    type="source"
                    position={Position.Right}
                    id={`out-${asset.id}-${c.name}`}
                    className="!z-20 !h-2.5 !w-2.5 !bg-emerald-500"
                    style={{ top: '50%' }}
                  />
                )}
                <button
                  type="button"
                  onClick={() => onSelectColumn(asset.id, c.name)}
                  className={`flex h-full w-full items-center px-3 text-left font-mono text-xs ${tone} ${
                    isSelected ? 'bg-emerald-100 dark:bg-emerald-900/40' : onPath ? 'bg-emerald-50 dark:bg-emerald-900/20' : 'hover:bg-slate-50 dark:hover:bg-slate-800'
                  } ${highlightColumns.has(key) ? 'bg-amber-50 dark:bg-amber-900/20' : ''}`}
                >
                  <span className="truncate">{c.name}</span>
                  {c.data_type && <span className="ml-auto pl-2 text-[10px] text-slate-400">{c.data_type}</span>}
                </button>
              </li>
            )
          })}
        </ul>
      )}
      {/* Source handle (right, output) for table-level edges */}
      {!columnMode && <Handle type="source" position={Position.Right} className="!h-3 !w-3 !bg-emerald-500" />}
    </div>
  )
}

const nodeTypes = { asset: AssetNode }

interface Props {
  graph: LineageGraph
  focusAssetId: string
  onOpenAsset?: (id: string) => void
  consumerMode?: boolean
  impact?: ImpactSummary | null
  showImpactCard?: boolean
  depth?: number
  onDepthChange?: (d: number) => void
}

const DEPTHS = [1, 2, 3, 5, 10]

const DIRS = [
  { id: 'upstream', label: 'Upstream' },
  { id: 'all', label: 'All' },
  { id: 'downstream', label: 'Downstream' },
] as const

type Dir = (typeof DIRS)[number]['id']

const SOURCE_FILTERS = [
  { id: 'all', label: 'All' },
  { id: 'dbt', label: 'dbt' },
  { id: 'snowflake', label: 'Snowflake' },
] as const

type SourceFilter = (typeof SOURCE_FILTERS)[number]['id']

const ACCOUNT_USAGE_SOURCES = new Set(['snowflake_dependency', 'query_history', 'snowflake_access_history'])

function sourcesOf(edge: { edge_source?: string; edge_sources?: string[] }): string[] {
  if (edge.edge_sources && edge.edge_sources.length > 0) return edge.edge_sources
  return edge.edge_source ? [edge.edge_source] : []
}

function matchesSourceFilter(sources: string[], filter: SourceFilter): boolean {
  if (filter === 'all') return true
  if (filter === 'dbt') return sources.some((s) => s.toLowerCase() === 'dbt')
  return sources.some((s) => s.toLowerCase() !== 'dbt')
}

function layoutGraph(nodes: FlowNode[], edges: Edge[]): Map<string, { x: number; y: number }> {
  const g = new dagre.graphlib.Graph()
  g.setDefaultEdgeLabel(() => ({}))
  g.setGraph({ rankdir: 'LR', nodesep: 40, ranksep: 110, marginx: 24, marginy: 24 })
  for (const n of nodes) {
    const cols = n.data.expanded || n.data.columnMode ? n.data.asset.columns.length : 0
    const h = HEADER_H + 32 + (cols > 0 ? cols * ROW_H : 0) + 8
    g.setNode(n.id, { width: NODE_W, height: h })
  }
  for (const e of edges) g.setEdge(e.source, e.target)
  dagre.layout(g)
  const positions = new Map<string, { x: number; y: number }>()
  for (const n of nodes) {
    const pos = g.node(n.id)
    if (pos) positions.set(n.id, { x: pos.x - NODE_W / 2, y: pos.y - (pos.height ?? 120) / 2 })
  }
  return positions
}

function buildFlowGraph(
  graph: LineageGraph,
  opts: { focusId: string; direction: Dir; sourceFilter: SourceFilter; columnMode: boolean; expanded: Set<string>; selected: { node: string; col?: string } | null; searchQuery: string },
) {
  const focusId = opts.focusId
  const filteredGraphEdges = graph.edges.filter((e) => matchesSourceFilter(sourcesOf(e), opts.sourceFilter))
  // adjacency
  const down = new Map<string, string[]>()
  const up = new Map<string, string[]>()
  for (const e of filteredGraphEdges) {
    if (!down.has(e.from)) down.set(e.from, [])
    if (!up.has(e.to)) up.set(e.to, [])
    down.get(e.from)!.push(e.to)
    up.get(e.to)!.push(e.from)
  }
  const reach = (start: string, adj: Map<string, string[]>) => {
    const seen = new Set([start])
    const stack = [start]
    while (stack.length) {
      for (const nxt of adj.get(stack.pop()!) ?? []) {
        if (!seen.has(nxt)) { seen.add(nxt); stack.push(nxt) }
      }
    }
    return seen
  }
  const upstream = reach(focusId, up)
  const downstream = reach(focusId, down)
  const connected = opts.sourceFilter === 'all' ? null : new Set([...upstream, ...downstream])
  const keep = opts.direction === 'upstream' ? upstream : opts.direction === 'downstream' ? downstream : connected
  const visibleNodes = graph.nodes.filter((n) => !keep || keep.has(n.id))
  const visibleIds = new Set(visibleNodes.map((n) => n.id))
  const visibleEdges = filteredGraphEdges.filter((e) => visibleIds.has(e.from) && visibleIds.has(e.to))
  const colLookup = new Map<string, string>()
  for (const n of graph.nodes) {
    for (const c of n.columns) colLookup.set(`${n.id}::${c.name.toLowerCase()}`, c.name)
  }
  const resolveCol = (nodeId: string, col: string): string | null => colLookup.get(`${nodeId}::${col.toLowerCase()}`) ?? null
  const seenColEdge = new Set<string>()
  const resolvedColEdges = graph.column_edges
    .filter((e) => visibleIds.has(e.from) && visibleIds.has(e.to) && matchesSourceFilter(sourcesOf(e), opts.sourceFilter))
    .map((e) => {
      const fromCol = resolveCol(e.from, e.from_column)
      const toCol = resolveCol(e.to, e.to_column)
      if (!fromCol || !toCol) return null
      const dedupeKey = `${e.from}::${fromCol}>${e.to}::${toCol}`
      if (seenColEdge.has(dedupeKey)) return null
      seenColEdge.add(dedupeKey)
      return { from: e.from, from_column: fromCol, to: e.to, to_column: toCol, transform: e.transform, edge_source: e.edge_source, edge_sources: e.edge_sources }
    })
    .filter((e): e is NonNullable<typeof e> => e !== null)
  const visibleColEdges = resolvedColEdges

  // Trace path from selected node/column.
  let trace: null | { nodes: Set<string>; edges: Set<string>; columns: Set<string> | null } = null
  if (opts.selected) {
    if (opts.selected.col) {
      const startKey = colKey(opts.selected.node, opts.selected.col)
      const cDown = new Map<string, string[]>()
      const cUp = new Map<string, string[]>()
      for (const ce of visibleColEdges) {
        const f = colKey(ce.from, ce.from_column)
        const t = colKey(ce.to, ce.to_column)
        if (!cDown.has(f)) cDown.set(f, [])
        if (!cUp.has(t)) cUp.set(t, [])
        cDown.get(f)!.push(t)
        cUp.get(t)!.push(f)
      }
      const cu = reach(startKey, cUp)
      const cd = reach(startKey, cDown)
      const cols = new Set([...cu, ...cd])
      const nodeSet = new Set<string>()
      for (const k of cols) nodeSet.add(k.split('::')[0])
      const edgeSet = new Set<string>()
      for (const ce of visibleColEdges) {
        const f = colKey(ce.from, ce.from_column)
        const t = colKey(ce.to, ce.to_column)
        if (cu.has(f) && cu.has(t)) edgeSet.add(`c|${f}>${t}`)
        if (cd.has(f) && cd.has(t)) edgeSet.add(`c|${f}>${t}`)
      }
      trace = { nodes: nodeSet, edges: edgeSet, columns: cols }
    } else {
      const nUp = reach(opts.selected.node, up)
      const nDown = reach(opts.selected.node, down)
      const nodeSet = new Set([...nUp, ...nDown])
      const edgeSet = new Set<string>()
      for (const e of visibleEdges) {
        if (nUp.has(e.from) && nUp.has(e.to)) edgeSet.add(`t|${e.from}>${e.to}`)
        if (nDown.has(e.from) && nDown.has(e.to)) edgeSet.add(`t|${e.from}>${e.to}`)
      }
      trace = { nodes: nodeSet, edges: edgeSet, columns: null }
    }
  }

  const nodes: FlowNode[] = visibleNodes.map((n) => ({
    id: n.id,
    type: 'asset',
    position: { x: 0, y: 0 },
    selected: opts.selected?.node === n.id,
    data: {
      asset: n,
      expanded: opts.expanded.has(n.id),
      columnMode: opts.columnMode,
      selectedColumn: opts.selected?.node === n.id ? (opts.selected.col ?? null) : null,
      traceNodes: trace?.nodes ?? null,
      traceColumns: trace?.columns ?? null,
      searchQuery: opts.searchQuery,
      onToggleExpand: () => {},
      onSelectNode: () => {},
      onSelectColumn: () => {},
      highlightColumns: new Set<string>(),
    },
  }))

  const edges: Edge[] = []
  const highLightColor = '#10b981'
  const dimColor = '#cbd5e1'
  if (opts.columnMode) {
    for (const ce of visibleColEdges) {
      const key = `c|${colKey(ce.from, ce.from_column)}>${colKey(ce.to, ce.to_column)}`
      const active = trace?.edges.has(key) ?? false
      edges.push({
        id: key,
        source: ce.from,
        sourceHandle: `out-${ce.from}-${ce.from_column}`,
        target: ce.to,
        targetHandle: `in-${ce.to}-${ce.to_column}`,
        data: { edgeSource: ce.edge_source },
        animated: active,
        style: { stroke: trace ? (active ? highLightColor : dimColor) : '#94a3b8', strokeWidth: active ? 2.5 : 1.5 },
        markerEnd: { type: MarkerType.ArrowClosed, width: 14, height: 14, color: trace ? (active ? highLightColor : dimColor) : '#94a3b8' },
      })
    }
  } else {
    for (const e of visibleEdges) {
      const key = `t|${e.from}>${e.to}`
      const active = trace?.edges.has(key) ?? false
      edges.push({
        id: key,
        source: e.from,
        target: e.to,
        data: { edgeSource: e.edge_source },
        animated: active,
        style: { stroke: trace ? (active ? highLightColor : dimColor) : '#94a3b8', strokeWidth: active ? 2.5 : 1.5 },
        markerEnd: { type: MarkerType.ArrowClosed, width: 16, height: 16, color: trace ? (active ? highLightColor : dimColor) : '#94a3b8' },
      })
    }
  }
  return { nodes, edges, trace }
}

function ExplorerInner({ graph, focusAssetId, onOpenAsset, consumerMode = false, impact, showImpactCard, depth, onDepthChange }: Props) {
  const [direction, setDirection] = useState<Dir>('all')
  const [sourceFilter, setSourceFilter] = useState<SourceFilter>('all')
  const [columnMode, setColumnMode] = useState(false)
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const [selected, setSelected] = useState<{ node: string; col?: string } | null>(null)
  const [search, setSearch] = useState('')
  const [fullscreen, setFullscreen] = useState(false)
  const rf = useReactFlow()
  const [nodes, setNodes, onNodesChange] = useNodesState<FlowNode>([])
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>([])

  const focusId = focusAssetId
  const built = useMemo(
    () => buildFlowGraph(graph, { focusId, direction, sourceFilter, columnMode, expanded, selected, searchQuery: search }),
    [graph, focusId, direction, sourceFilter, columnMode, expanded, selected, search],
  )

  const hasAccountUsageSource = useMemo(() => {
    const avail = graph.lineage_meta?.sources_available ?? []
    if (avail.some((s) => ACCOUNT_USAGE_SOURCES.has(s))) return true
    return graph.edges.some((e) => sourcesOf(e).some((s) => ACCOUNT_USAGE_SOURCES.has(s)))
  }, [graph])

  // Apply dagre layout and stable callbacks.
  const withHandlers = useCallback(
    (ns: FlowNode[]): FlowNode[] =>
      ns.map((n) => ({
        ...n,
        data: {
          ...n.data,
          onToggleExpand: (id: string) => setExpanded((prev) => { const next = new Set(prev); if (next.has(id)) next.delete(id); else next.add(id); return next }),
          onSelectNode: (id: string) => setSelected({ node: id }),
          onSelectColumn: (id: string, col: string) => setSelected((prev) => (prev?.node === id && prev.col === col ? { node: id } : { node: id, col })),
        },
      })),
    [],
  )

  useEffect(() => {
    const positioned = built.nodes
    const positions = layoutGraph(positioned, built.edges)
    const laidOut = positioned.map((n) => ({ ...n, position: positions.get(n.id) ?? { x: 0, y: 0 } }))
    setNodes(withHandlers(laidOut))
    setEdges(built.edges)
    // Fit after layout settles
    const t = setTimeout(() => {
      try { rf.fitView({ padding: 0.2, duration: 200 }) } catch { /* ignore */ }
    }, 60)
    return () => clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [built, withHandlers, setNodes, setEdges])

  const focusAsset = graph.nodes.find((n) => n.id === focusId)
  const selNode = selected ? graph.nodes.find((n) => n.id === selected.node) : null

  const handleOpenAsset = (id: string) => {
    if (onOpenAsset) onOpenAsset(id)
  }

  const upstreamNeighbors = selNode ? [...new Set(graph.edges.filter((e) => e.to === selNode.id).map((e) => e.from))] : []
  const downstreamNeighbors = selNode ? [...new Set(graph.edges.filter((e) => e.from === selNode.id).map((e) => e.to))] : []
  const nameOf = (id: string) => graph.nodes.find((n) => n.id === id)?.name ?? id

  return (
    <div className={fullscreen ? 'fixed inset-0 z-[60] flex flex-col gap-3 bg-white p-4 dark:bg-slate-950' : 'space-y-3'}>
      <div className="flex flex-col gap-3 xl:flex-row xl:items-end xl:justify-between">
        <div>
          <h3 className="flex items-center gap-2 text-lg font-bold text-slate-900 dark:text-slate-100">
            <GitBranch className="h-5 w-5 text-emerald-600" /> Data Lineage Flow
          </h3>
          <p className="mt-0.5 text-sm text-slate-500">
            Focus: <span className="font-mono text-xs text-slate-700 dark:text-slate-300">{focusAsset?.asset_key ?? focusId}</span>
            {graph.truncated && <span className="ml-2 text-amber-600">· graph truncated to 200 nodes</span>}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {onDepthChange && depth != null && (
            <SelectMenu
              value={String(depth)}
              onValueChange={(v) => onDepthChange(Number(v))}
              ariaLabel="Depth"
              className="w-[120px]"
              options={DEPTHS.map((d) => ({ value: String(d), label: `${d} hop${d > 1 ? 's' : ''}` }))}
            />
          )}
          <div className="inline-flex rounded-full bg-slate-100 p-1 dark:bg-slate-800" role="group" aria-label="Direction">
            {DIRS.map((d) => (
              <button
                key={d.id}
                type="button"
                onClick={() => setDirection(d.id)}
                className={`h-8 rounded-full px-3 text-xs font-medium transition-colors ${
                  direction === d.id ? 'bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900' : 'text-slate-600 hover:bg-white dark:text-slate-300 dark:hover:bg-slate-700'
                }`}
              >
                {d.label}
              </button>
            ))}
          </div>
          <div className="inline-flex rounded-full bg-slate-100 p-1 dark:bg-slate-800" role="group" aria-label="Lineage source">
            {SOURCE_FILTERS.map((sf) => (
              <button
                key={sf.id}
                type="button"
                onClick={() => setSourceFilter(sf.id)}
                className={`h-8 rounded-full px-3 text-xs font-medium transition-colors ${
                  sourceFilter === sf.id ? 'bg-emerald-600 text-white' : 'text-slate-600 hover:bg-white dark:text-slate-300 dark:hover:bg-slate-700'
                }`}
              >
                {sf.label}
              </button>
            ))}
          </div>
          <label className="inline-flex h-9 cursor-pointer items-center gap-2 rounded-md border border-slate-200 bg-white px-3 text-sm dark:border-slate-700 dark:bg-slate-900">
            <input type="checkbox" checked={columnMode} onChange={(e) => { setColumnMode(e.target.checked); setSelected(null) }} />
            Column lineage
          </label>
          <div className="relative w-full sm:w-56">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search node or column"
              className="h-9 w-full rounded-md border border-slate-200 bg-white pl-8 pr-2 text-sm dark:border-slate-700 dark:bg-slate-900"
            />
          </div>
          <Button variant="outline" size="sm" onClick={() => setFullscreen((f) => !f)}>
            {fullscreen ? 'Exit fullscreen' : 'Fullscreen'}
          </Button>
        </div>
      </div>

      {hasAccountUsageSource && graph.lineage_meta?.account_usage_latency_note && (
        <div className="flex items-start gap-2 rounded-lg border border-sky-200 bg-sky-50/70 px-3 py-2 text-xs text-sky-900 dark:border-sky-800 dark:bg-sky-950/30 dark:text-sky-200">
          <Info className="mt-0.5 h-3.5 w-3.5 shrink-0 text-sky-600 dark:text-sky-400" />
          <div className="min-w-0 flex-1">
            <span>{graph.lineage_meta.account_usage_latency_note}</span>
            {graph.lineage_meta.sources_available && graph.lineage_meta.sources_available.length > 0 && (
              <div className="mt-1.5 flex flex-wrap items-center gap-1">
                {graph.lineage_meta.sources_available.map((s) => (
                  <Badge key={s} variant="palette" className={`${edgeSourceBadgeClass(s)} !px-1.5 !py-0 !text-[10px]`}>
                    {edgeSourceLabel(s)}
                  </Badge>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {showImpactCard && impact && (
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          <ImpactStat label="Downstream assets" value={impact.total_downstream_assets} />
          <ImpactStat label="PII impacted" value={impact.pii_impacted_count} tone={impact.pii_impacted_count > 0 ? 'danger' : 'default'} />
          <ImpactStat label="Verified impacted" value={impact.verified_impacted_count} tone={impact.verified_impacted_count > 0 ? 'warn' : 'default'} />
          <ImpactStat label="Max depth" value={impact.max_depth} />
        </div>
      )}
      {showImpactCard && impact && impact.impacted_assets.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {impact.impacted_assets.map((a: ImpactedAsset) => (
            <Link
              key={`${a.asset_id}-${a.level}`}
              to={`/table/${encodeURIComponent(a.asset_key)}/schema`}
              className="inline-flex items-center gap-1 rounded-full border border-slate-200 bg-white px-2 py-0.5 text-[11px] hover:border-emerald-400 dark:border-slate-700 dark:bg-slate-900"
            >
              <span className="font-medium">{a.name}</span>
              {a.has_pii && <Badge variant="palette" className={`${piiBadgeClass} !px-1 !py-0 !text-[9px]`}>PII</Badge>}
              {a.certification_status === 'verified' && <Badge variant="palette" className={`${certificationBadgeClass('verified')} !px-1 !py-0 !text-[9px]`}>verified</Badge>}
              <span className="text-slate-400">L{a.level}</span>
            </Link>
          ))}
        </div>
      )}

      <div className={`relative flex overflow-hidden rounded-xl border border-slate-200 bg-slate-50 dark:border-slate-700 dark:bg-slate-950 ${fullscreen ? 'min-h-0 flex-1' : 'h-[640px]'}`}>
        <div className="relative min-w-0 flex-1">
          <ReactFlow
            nodes={nodes}
            edges={edges}
            onNodesChange={onNodesChange}
            onEdgesChange={onEdgesChange}
            nodeTypes={nodeTypes}
            fitView
            minZoom={0.2}
            maxZoom={1.8}
            proOptions={{ hideAttribution: true }}
            onPaneClick={() => setSelected(null)}
          >
            <Background gap={18} size={1.5} />
            <Controls showInteractive={false} />
            <MiniMap pannable zoomable nodeColor={(n) => ((n.id as string) === focusId ? '#10b981' : '#cbd5e1')} />
          </ReactFlow>
        </div>

        {selNode && (
          <aside className="z-40 flex w-80 shrink-0 flex-col overflow-y-auto border-l border-slate-200 bg-white dark:border-slate-700 dark:bg-slate-900 max-md:absolute max-md:inset-y-0 max-md:right-0">
            <div className="flex items-start justify-between gap-2 border-b border-slate-200 p-4 dark:border-slate-700">
              <div className="min-w-0">
                <div className="flex items-center gap-1.5 text-xs font-medium text-slate-500">
                  <PlatformIcon platform={selNode.platform} className="h-3.5 w-3.5" />
                  <span>{platformLabel(selNode.platform)}</span>
                  <span>·</span>
                  <span>{selected?.col ? 'Column' : 'Asset'}</span>
                </div>
                <h4 className={`mt-0.5 break-words text-base font-semibold ${selected?.col ? 'font-mono' : ''}`}>
                  {selected?.col ?? selNode.name}
                </h4>
                <p className="mt-0.5 break-words font-mono text-[11px] text-slate-500">
                  {selected?.col ? `In ${selNode.name}` : assetAddressPath(selNode)}
                </p>
              </div>
              <Button variant="ghost" size="icon" onClick={() => setSelected(null)} aria-label="Close details">
                <X className="h-4 w-4" />
              </Button>
            </div>
            <div className="space-y-4 p-4">
              {selected?.col && (
                <div className="space-y-1.5">
                  <div className="text-xs font-medium text-slate-500">Column edges</div>
                  {graph.column_edges
                    .filter((ce) => (ce.from === selNode.id && ce.from_column === selected.col) || (ce.to === selNode.id && ce.to_column === selected.col))
                    .map((ce, i) => {
                      const ceSources = sourcesOf(ce)
                      return (
                        <div key={i} className="rounded-md border p-2 font-mono text-[11px] dark:border-slate-700">
                          <div className="flex items-center gap-1">
                            <span>{ce.from_column}</span>
                            <ArrowRight className="h-3 w-3" />
                            <span>{ce.to_column}</span>
                            <Badge variant="outline" className="ml-auto !text-[9px]">{ce.transform}</Badge>
                          </div>
                          <div className="mt-1 text-slate-500">{nameOf(ce.from)} → {nameOf(ce.to)}</div>
                          {ceSources.length > 0 && (
                            <div className="mt-1 flex flex-wrap gap-1 font-sans">
                              {ceSources.map((s) => (
                                <Badge key={s} variant="palette" className={`${edgeSourceBadgeClass(s)} !px-1 !py-0 !text-[9px]`}>
                                  {edgeSourceLabel(s)}
                                </Badge>
                              ))}
                            </div>
                          )}
                        </div>
                      )
                    })}
                  {graph.column_edges.filter((ce) => (ce.from === selNode.id && ce.from_column === selected.col) || (ce.to === selNode.id && ce.to_column === selected.col)).length === 0 && (
                    <p className="text-xs text-slate-500">No column lineage recorded.</p>
                  )}
                </div>
              )}
              {!selected?.col && (
                <>
                  {!consumerMode && selNode.id !== focusId && onOpenAsset && (
                    <button
                      type="button"
                      onClick={() => handleOpenAsset(selNode.id)}
                      className="text-sm font-medium text-emerald-700 underline decoration-emerald-500 underline-offset-4 dark:text-emerald-400"
                    >
                      Open in Data Catalog
                    </button>
                  )}
                  <section>
                    <h5 className="mb-2 text-sm font-semibold">Reads from ({upstreamNeighbors.length})</h5>
                    {upstreamNeighbors.length === 0 && <p className="text-xs text-slate-500">Nothing upstream.</p>}
                    <div className="space-y-1">
                      {upstreamNeighbors.map((id) => {
                        const edge = graph.edges.find((e) => e.from === id && e.to === selNode.id)
                        const srcs = edge ? sourcesOf(edge) : []
                        return (
                          <button key={id} type="button" onClick={() => setSelected({ node: id })} title={srcs.length ? `Sources: ${srcs.map(edgeSourceLabel).join(', ')}` : undefined} className="flex w-full flex-col gap-1 rounded-md px-2 py-1.5 text-left text-xs hover:bg-slate-50 dark:hover:bg-slate-800">
                            <div className="flex w-full items-center gap-2">
                              <ArrowLeft className="h-3.5 w-3.5 shrink-0 text-slate-400" /> <span className="min-w-0 flex-1 truncate">{nameOf(id)}</span>
                            </div>
                            {srcs.length > 0 && (
                              <div className="flex flex-wrap gap-1 pl-5">
                                {srcs.map((s) => (
                                  <Badge key={s} variant="palette" className={`${edgeSourceBadgeClass(s)} !px-1 !py-0 !text-[9px]`}>{edgeSourceLabel(s)}</Badge>
                                ))}
                              </div>
                            )}
                          </button>
                        )
                      })}
                    </div>
                  </section>
                  <section>
                    <h5 className="mb-2 text-sm font-semibold">Feeds into ({downstreamNeighbors.length})</h5>
                    {downstreamNeighbors.length === 0 && <p className="text-xs text-slate-500">Nothing downstream.</p>}
                    <div className="space-y-1">
                      {downstreamNeighbors.map((id) => {
                        const edge = graph.edges.find((e) => e.from === selNode.id && e.to === id)
                        const srcs = edge ? sourcesOf(edge) : []
                        return (
                          <button key={id} type="button" onClick={() => setSelected({ node: id })} title={srcs.length ? `Sources: ${srcs.map(edgeSourceLabel).join(', ')}` : undefined} className="flex w-full flex-col gap-1 rounded-md px-2 py-1.5 text-left text-xs hover:bg-slate-50 dark:hover:bg-slate-800">
                            <div className="flex w-full items-center gap-2">
                              <ArrowRight className="h-3.5 w-3.5 shrink-0 text-slate-400" /> <span className="min-w-0 flex-1 truncate">{nameOf(id)}</span>
                            </div>
                            {srcs.length > 0 && (
                              <div className="flex flex-wrap gap-1 pl-5">
                                {srcs.map((s) => (
                                  <Badge key={s} variant="palette" className={`${edgeSourceBadgeClass(s)} !px-1 !py-0 !text-[9px]`}>{edgeSourceLabel(s)}</Badge>
                                ))}
                              </div>
                            )}
                          </button>
                        )
                      })}
                    </div>
                  </section>
                </>
              )}
              <section>
                <h5 className="mb-2 text-sm font-semibold">{selNode.columns.length} Attributes</h5>
                <div className="space-y-0.5">
                  {selNode.columns.map((c) => (
                    <button
                      key={c.name}
                      type="button"
                      onClick={() => setSelected({ node: selNode.id, col: c.name })}
                      className="flex w-full items-center justify-between rounded px-2 py-1 text-left font-mono text-xs hover:bg-slate-50 dark:hover:bg-slate-800"
                    >
                      <span>{c.name}</span>
                      <span className="font-sans text-[10px] text-slate-400">{graph.column_edges.some((ce) => (ce.from === selNode.id && ce.from_column === c.name) || (ce.to === selNode.id && ce.to_column === c.name)) ? 'trace' : 'no lineage'}</span>
                    </button>
                  ))}
                </div>
              </section>
            </div>
          </aside>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-4 text-xs text-slate-500">
        {['model', 'source', 'seed', 'snapshot', 'table', 'view'].map((t) => (
          <span key={t} className="inline-flex items-center gap-1.5">
            <Badge variant="palette" className={`${typeBadgeClass(t)} !px-1 !py-0 !text-[9px]`}>{t}</Badge>
          </span>
        ))}
        <span>Scroll to zoom · drag to pan · click node to trace</span>
      </div>
    </div>
  )
}

function ImpactStat({ label, value, tone = 'default' }: { label: string; value: number; tone?: 'default' | 'danger' | 'warn' }) {
  return (
    <div className={`rounded-lg border p-3 ${tone === 'danger' ? 'border-red-200 bg-red-50 dark:border-red-900 dark:bg-red-950/40' : tone === 'warn' ? 'border-amber-200 bg-amber-50 dark:border-amber-900 dark:bg-amber-950/40' : 'border-slate-200 bg-white dark:border-slate-700 dark:bg-slate-900'}`}>
      <div className="text-[11px] text-slate-500">{label}</div>
      <div className="mt-0.5 text-xl font-bold tabular-nums">{value}</div>
    </div>
  )
}

export default function LineageFlowExplorer(props: Props) {
  return (
    <ReactFlowProvider>
      <ExplorerInner {...props} />
    </ReactFlowProvider>
  )
}