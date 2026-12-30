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

/** True when the user has one of the given role bindings globally or for the domain slug. */
export function hasRoleBinding(me: MeResponse | null, roles: string[], domainSlug?: string | null): boolean {
  if (!me) return false
  return me.role_bindings.some(
    (b) => roles.includes(b.role) && (!b.domain_id || (domainSlug != null && b.domain_slug === domainSlug)),
  )
}
