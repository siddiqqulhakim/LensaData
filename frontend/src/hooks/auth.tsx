import { createContext, useCallback, useContext, useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, ApiError } from '@/api/client'
import type { MeResponse } from '@/api/client'

interface AuthContextValue {
  me: MeResponse | null
  isLoading: boolean
  error: Error | null
  refresh: () => Promise<void>
  logout: () => Promise<void>
}

const AuthContext = createContext<AuthContextValue | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient()
  const [loginVersion, setLoginVersion] = useState(0)

  const query = useQuery({
    queryKey: ['me', loginVersion],
    queryFn: async () => {
      try {
        return await api.me()
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          return null
        }
        throw err
      }
    },
    retry: false,
    staleTime: 30_000,
  })

  const refresh = useCallback(async () => {
    setLoginVersion((v) => v + 1)
    await queryClient.invalidateQueries({ queryKey: ['me'] })
  }, [queryClient])

  const logout = useCallback(async () => {
    await api.logout()
    await refresh()
  }, [refresh])

  const value = useMemo<AuthContextValue>(
    () => ({
      me: query.data ?? null,
      isLoading: query.isLoading,
      error: query.error instanceof Error ? query.error : null,
      refresh,
      logout,
    }),
    [query.data, query.isLoading, query.error, refresh, logout],
  )

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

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
