import { createContext, useContext } from 'react'
import type { MeResponse } from '@/api/client'

export interface AuthContextValue {
  me: MeResponse | null
  isLoading: boolean
  error: Error | null
  refresh: () => Promise<void>
  logout: () => Promise<void>
}

export const AuthContext = createContext<AuthContextValue | null>(null)

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useAuth must be used within AuthProvider')
  return ctx
}

/** Hook to check a permission globally or for a specific domain. */
export function usePermission(permission: string, domainId?: string | null): boolean {
  const { me } = useAuth()
  if (!me) return false
  if (domainId) {
    const dp = me.domain_permissions.find((d) => d.domain_id === domainId)
    return Boolean(dp?.permissions.includes(permission))
  }
  return me.permissions.includes(permission)
}

/** Returns domains where the user has the given permission (for cross-domain nav). */
export function useDomainsWithPermission(permission: string) {
  const { me } = useAuth()
  if (!me) return []
  return me.domain_permissions.filter((d) => d.permissions.includes(permission))
}

/** True when the user has the permission globally or in at least one domain. */
export function useHasPermissionAnywhere(permission: string): boolean {
  const { me } = useAuth()
  if (!me) return false
  if (me.permissions.includes(permission)) return true
  return me.domain_permissions.some((d) => d.permissions.includes(permission))
}

/** Pure helper: true if me holds any of the given permissions globally or in at least one domain. */
export function hasAnyPermission(me: MeResponse | null, permissions: readonly string[]): boolean {
  if (!me) return false
  for (const perm of permissions) {
    if (me.permissions.includes(perm)) return true
    if (me.domain_permissions.some((d) => d.permissions.includes(perm))) return true
  }
  return false
}

/** True when the user holds any of the given permissions globally or in at least one domain. */
export function useHasAnyPermission(permissions: readonly string[]): boolean {
  const { me } = useAuth()
  return hasAnyPermission(me, permissions)
}

/** Shared permission requirements driving sidebar visibility, landing redirect, and page tabs. */
export const NAV_PERMS = {
  dashboard: ['catalog:read', 'quality:read', 'scorecard:read', 'metadata:read', 'admin:manage'],
  explore: ['catalog:read', 'metadata:read'],
  marketplace: ['marketplace:read', 'marketplace:restricted:read', 'admin:manage'],
  quality: ['quality:read', 'metadata:read'],
  domains: ['domains:read', 'domains:manage', 'metadata:read', 'admin:manage'],
  glossary: ['glossary:read', 'metadata:read'],
  tags: ['tags:read', 'metadata:read'],
  approvals: ['approvals:read', 'metadata:read'],
  piiGaps: ['scorecard:read', 'catalog:security:read', 'metadata:read', 'admin:manage'],
  duplicates: ['catalog:read', 'metadata:read', 'admin:manage'],
  ingestion: ['services:read', 'services:manage', 'ingestion:read', 'ingestion:run', 'ingestion:dbt:upload', 'admin:manage'],
  settings: ['users:read', 'users:manage', 'roles:read', 'roles:manage', 'audit:read', 'diagnostics:run', 'system:nuke', 'admin:manage'],
  settingsUsers: ['users:read', 'users:manage', 'admin:manage'],
  settingsRoles: ['roles:read', 'roles:manage', 'admin:manage'],
  settingsAudit: ['audit:read', 'admin:manage'],
  settingsDiagnostics: ['diagnostics:run', 'ingestion:run', 'admin:manage'],
  settingsApplication: ['system:nuke', 'admin:manage'],
} as const

/** True when the user has one of the given role bindings globally or for the domain slug. */
export function hasRoleBinding(me: MeResponse | null, roles: string[], domainSlug?: string | null): boolean {
  if (!me) return false
  return me.role_bindings.some(
    (b) => roles.includes(b.role) && (!b.domain_id || (domainSlug != null && b.domain_slug === domainSlug)),
  )
}
