import type { TagItem } from '@/api/client'

export type Edits = {
  description?: string
  tier?: string
  certification_status?: string
  owner_user_id?: string
  steward_user_id?: string
  column_desc: Record<string, string>
  glossary_add: { term_id: string; column_name: string }[]
  glossary_remove: string[]
}

export const emptyEdits: Edits = {
  column_desc: {},
  glossary_add: [],
  glossary_remove: [],
}

export function cloneEdits(e: Edits): Edits {
  return {
    ...e,
    column_desc: { ...e.column_desc },
    glossary_add: [...e.glossary_add],
    glossary_remove: [...e.glossary_remove],
  }
}

export type DbtMeta = {
  dbt?: {
    compiled_code?: string
    raw_code?: string
    config?: Record<string, unknown>
    project?: Record<string, unknown>
    catalog_stats?: Record<string, unknown>
    catalog_comment?: string
    original_file_path?: string
    patch_path?: string
    relation_name?: string
    fqn?: string[]
    checksum?: unknown
    refs?: unknown[]
    sources?: unknown[]
    meta?: Record<string, unknown>
    uid?: string
  }
  [key: string]: unknown
}

export function tagIdOf(t: TagItem): string {
  return t.tag_id || t.id
}
