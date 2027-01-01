export type ExploreEntityMode = 'assets' | 'columns' | 'glossary' | 'tags' | 'domains'

export interface ExploreFilterState {
  entity: ExploreEntityMode
  platforms: string[]
  assetTypes: string[]
  domains: string[]
  services: string[]
  databases: string[]
  schemas: string[]
  owners: string[]
  tiers: string[]
  certifications: string[]
  tags: string[]
  glossaryTerms: string[]
  dataProducts: string[]
  runStatuses: string[]
  policyKinds: string[]
  pii: boolean
  hasPolicy: boolean
  isSecure: boolean
}

export interface AssetTypeSubOption {
  value: string
  label: string
}

export const DATASET_SUBTYPES: AssetTypeSubOption[] = [
  { value: 'table', label: 'Tables' },
  { value: 'view', label: 'Views' },
  { value: 'seed', label: 'Seeds' },
  { value: 'source', label: 'Sources' },
  { value: 'model', label: 'Models' },
  { value: 'snapshot', label: 'Snapshots' },
  { value: 'semantic_view', label: 'Semantic Views' },
  { value: 'dataset', label: 'BI Datasets' },
]

export const CHART_SUBTYPES: AssetTypeSubOption[] = [
  { value: 'dashboard', label: 'Dashboards' },
  { value: 'report', label: 'Reports' },
  { value: 'dataflow', label: 'Dataflows' },
]

export const DATASET_TYPE_VALUES = DATASET_SUBTYPES.map((o) => o.value)
export const CHART_TYPE_VALUES = CHART_SUBTYPES.map((o) => o.value)

export function parseEntityMode(raw: string | null): ExploreEntityMode {
  switch ((raw ?? '').toLowerCase()) {
    case 'columns':
      return 'columns'
    case 'glossary':
      return 'glossary'
    case 'tags':
      return 'tags'
    case 'domains':
      return 'domains'
    default:
      return 'assets'
  }
}

export function entityModeLabel(mode: ExploreEntityMode): string {
  switch (mode) {
    case 'columns':
      return 'Columns'
    case 'glossary':
      return 'Glossary Terms'
    case 'tags':
      return 'Tags'
    case 'domains':
      return 'Domains'
    default:
      return 'Assets'
  }
}

export function parseCsvParam(raw: string | null): string[] {
  if (!raw) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const part of raw.split(',')) {
    const v = part.trim()
    if (!v) continue
    const key = v.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    out.push(v)
  }
  return out
}

export function toggleCsvList(current: string[], value: string): string[] {
  const low = value.toLowerCase()
  const exists = current.some((x) => x.toLowerCase() === low)
  if (exists) {
    return current.filter((x) => x.toLowerCase() !== low)
  }
  return [...current, value]
}

export function toggleGroupTypes(current: string[], groupValues: string[]): string[] {
  const norm = new Set(current.map((v) => v.toLowerCase()))
  const allSelected = groupValues.every((v) => norm.has(v))
  if (allSelected) {
    return current.filter((v) => !groupValues.includes(v.toLowerCase()))
  }
  const out = [...current]
  for (const v of groupValues) {
    if (!norm.has(v)) out.push(v)
  }
  return out
}

export function isGroupFullySelected(selected: string[], groupValues: string[]): boolean {
  if (selected.length === 0) return false
  const norm = new Set(selected.map((v) => v.toLowerCase()))
  return groupValues.every((v) => norm.has(v))
}

export function isGroupPartiallySelected(selected: string[], groupValues: string[]): boolean {
  if (selected.length === 0) return false
  const norm = new Set(selected.map((v) => v.toLowerCase()))
  const hits = groupValues.filter((v) => norm.has(v)).length
  return hits > 0 && hits < groupValues.length
}

export function typeFilterSummaryLabel(entity: ExploreEntityMode, selectedAssetTypes: string[]): string {
  if (entity !== 'assets') return entityModeLabel(entity)
  if (selectedAssetTypes.length === 0) return 'Type of Asset'
  const norm = new Set(selectedAssetTypes.map((v) => v.toLowerCase()))
  const allDatasets = DATASET_TYPE_VALUES.every((v) => norm.has(v))
  const allCharts = CHART_TYPE_VALUES.every((v) => norm.has(v))
  if (allDatasets && selectedAssetTypes.length === DATASET_TYPE_VALUES.length) return 'Datasets'
  if (allCharts && selectedAssetTypes.length === CHART_TYPE_VALUES.length) return 'Charts'
  if (selectedAssetTypes.length === 1) return assetTypeLabel(selectedAssetTypes[0])
  return `Type (${selectedAssetTypes.length})`
}

const ASSET_TYPE_LABELS: Record<string, string> = {
  table: 'Table',
  view: 'View',
  model: 'Model',
  source: 'Source',
  seed: 'Seed',
  snapshot: 'Snapshot',
  semantic_view: 'Semantic View',
  dataset: 'BI Dataset',
  report: 'Report',
  dashboard: 'Dashboard',
  dataflow: 'Dataflow',
}

export function assetTypeLabel(raw: string): string {
  const low = raw.toLowerCase()
  return ASSET_TYPE_LABELS[low] ?? raw.replace(/_/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase())
}

const TIER_LABELS: Record<string, string> = {
  tier_1: 'Tier 1 (Critical)',
  tier_2: 'Tier 2 (Standard)',
  tier_3: 'Tier 3 (Low)',
}

export function tierDisplayLabel(raw: string): string {
  return TIER_LABELS[raw.toLowerCase()] ?? raw
}

const CERT_LABELS: Record<string, string> = {
  verified: 'Verified',
  deprecated: 'Deprecated',
  none: 'Uncertified',
}

export function certificationDisplayLabel(raw: string): string {
  return CERT_LABELS[raw.toLowerCase()] ?? raw
}

const POLICY_KIND_LABELS: Record<string, string> = {
  MASKING_POLICY: 'Masking Policy',
  ROW_ACCESS_POLICY: 'Row Access Policy',
  AGGREGATION_POLICY: 'Aggregation Policy',
  PROJECTION_POLICY: 'Projection Policy',
  PRIVACY_POLICY: 'Privacy Policy',
  OTHER: 'Other Policy',
}

export function policyKindLabel(raw: string): string {
  return POLICY_KIND_LABELS[raw.toUpperCase()] ?? raw
}

export function databaseFacetTitle(selectedPlatforms: string[], availablePlatforms: string[]): string {
  const active =
    selectedPlatforms.length > 0
      ? selectedPlatforms.map((p) => p.toLowerCase())
      : availablePlatforms.map((p) => p.toLowerCase())
  const hasPbi = active.includes('powerbi')
  const hasWarehouse = active.some((p) => p !== 'powerbi')
  if (hasPbi && !hasWarehouse) return 'Workspace'
  if (hasPbi && hasWarehouse) return 'Database / Workspace'
  return 'Database'
}

export function isPowerbiOnlySelection(selectedPlatforms: string[]): boolean {
  return selectedPlatforms.length > 0 && selectedPlatforms.every((p) => p.toLowerCase() === 'powerbi')
}
