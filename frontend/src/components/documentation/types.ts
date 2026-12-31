export type DocType = 'markdown' | 'pdf' | 'hackolade_erd'

export interface DocTypeDefinition {
  type: DocType
  label: string
  shortLabel: string
  description: string
  accept?: string
  maxSizeLabel?: string
}

/**
 * Extensible registry of supported documentation types.
 * Adding a future type (e.g. mermaid, image, external_link) only requires
 * appending an entry here and registering a renderer in DocumentationTab.
 */
export const DOC_TYPE_REGISTRY: DocTypeDefinition[] = [
  {
    type: 'markdown',
    label: 'Markdown Document',
    shortLabel: 'Markdown',
    description: 'Write rich notes, runbooks, business definitions, or tables with live preview.',
  },
  {
    type: 'pdf',
    label: 'PDF Document',
    shortLabel: 'PDF',
    description: 'Upload architecture diagrams, data contracts, or slide decks (inline viewer + download).',
    accept: '.pdf,application/pdf',
    maxSizeLabel: 'Max 25 MB',
  },
  {
    type: 'hackolade_erd',
    label: 'Hackolade ER Diagram',
    shortLabel: 'ER Diagram',
    description: 'Upload a Hackolade .hck.json model to render an interactive Entity-Relationship diagram.',
    accept: '.json,.hck.json,application/json',
    maxSizeLabel: 'Max 20 MB',
  },
]

export function docTypeMeta(type: string): DocTypeDefinition {
  return DOC_TYPE_REGISTRY.find((d) => d.type === type) ?? DOC_TYPE_REGISTRY[0]
}

export interface HackoladeBucket {
  id: string
  name: string
  color?: string
  description?: string
}

export interface HackoladeColumn {
  id: string
  name: string
  data_type: string
  is_pk: boolean
  is_fk: boolean
  is_required: boolean
  is_unique: boolean
  description?: string
}

export interface HackoladeEntity {
  id: string
  name: string
  bucket_id?: string
  bucket_name?: string
  description?: string
  columns: HackoladeColumn[]
}

export interface HackoladeRelationship {
  id: string
  name: string
  parent_entity_id: string
  parent_entity_name: string
  child_entity_id: string
  child_entity_name: string
  parent_columns: string[]
  child_columns: string[]
  parent_cardinality: string
  child_cardinality: string
  is_logical: boolean
  description?: string
}

export interface HackoladeDiagramView {
  id: string
  name: string
  entity_ids: string[]
}

export interface HackoladeERDModel {
  model_name: string
  description?: string
  db_vendor?: string
  methodology?: string
  buckets: HackoladeBucket[]
  entities: HackoladeEntity[]
  relationships: HackoladeRelationship[]
  diagram_views: HackoladeDiagramView[]
}

export function formatFileSize(bytes?: number | null): string {
  if (!bytes || bytes <= 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}
