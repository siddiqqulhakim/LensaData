import type { AdminPermission } from '@/api/client'

export interface PermissionGroup {
  id: string
  label: string
  description: string
  permissions: AdminPermission[]
}

const GROUP_ORDER: Array<{ id: string; label: string; description: string; match: (code: string) => boolean }> = [
  {
    id: 'catalog',
    label: 'Catalog & Assets',
    description: 'Explore, schema, lineage, security policies, profiling, sample data, sample queries, and asset documentation.',
    match: (c) => c.startsWith('catalog:') || c.startsWith('asset_docs:'),
  },
  {
    id: 'marketplace',
    label: 'Marketplace',
    description: 'Data Product storefront browsing, restricted products, sample data, lineage, and product documentation.',
    match: (c) => c.startsWith('marketplace:') || c.startsWith('marketplace_docs:'),
  },
  {
    id: 'quality',
    label: 'Data Quality',
    description: 'DQ assertions, summaries, and DQ_CURRENT_SCORE metrics.',
    match: (c) => c.startsWith('quality:'),
  },
  {
    id: 'governance',
    label: 'Governance',
    description: 'Domains, business glossary, tags & classifications, approval workflows, and compliance scorecard.',
    match: (c) =>
      c.startsWith('domains:') ||
      c.startsWith('glossary:') ||
      c.startsWith('tags:') ||
      c.startsWith('approvals:') ||
      c.startsWith('scorecard:'),
  },
  {
    id: 'ingestion',
    label: 'Ingestion & Connectors',
    description: 'Snowflake/dbt service registry, test connection, runs, logs, and artifact uploads.',
    match: (c) => c.startsWith('services:') || c.startsWith('ingestion:'),
  },
  {
    id: 'admin',
    label: 'Administration',
    description: 'User accounts, roles & permissions, audit logs, diagnostics, and destructive admin actions.',
    match: (c) =>
      c.startsWith('users:') ||
      c.startsWith('roles:') ||
      c.startsWith('audit:') ||
      c.startsWith('diagnostics:') ||
      c.startsWith('system:') ||
      c.startsWith('admin:'),
  },
  {
    id: 'legacy',
    label: 'Legacy Umbrella Permissions',
    description: 'Broad Fase 0 compatibility permissions. Leave unchecked on custom granular roles to enforce exact module access.',
    match: (c) => c.startsWith('metadata:'),
  },
]

export function groupPermissions(permissions: AdminPermission[]): PermissionGroup[] {
  const buckets = new Map<string, AdminPermission[]>()
  for (const def of GROUP_ORDER) buckets.set(def.id, [])
  const other: AdminPermission[] = []

  for (const p of permissions) {
    const def = GROUP_ORDER.find((g) => g.match(p.code))
    if (def) {
      buckets.get(def.id)!.push(p)
    } else {
      other.push(p)
    }
  }

  const result: PermissionGroup[] = []
  for (const def of GROUP_ORDER) {
    const list = buckets.get(def.id) ?? []
    if (list.length > 0) {
      result.push({ id: def.id, label: def.label, description: def.description, permissions: list })
    }
  }
  if (other.length > 0) {
    result.push({
      id: 'other',
      label: 'Other',
      description: 'Additional custom permissions.',
      permissions: other,
    })
  }
  return result
}
