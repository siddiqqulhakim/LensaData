import { useCallback, useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, ApiError } from '@/api/client'
import { AuthContext, type AuthContextValue } from '@/hooks/auth'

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
    const res = await api.logout()
    await refresh()
    if (res?.logout_url) {
      window.location.assign(res.logout_url)
    }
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
