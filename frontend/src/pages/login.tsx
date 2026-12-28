import { useState } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useNavigate } from 'react-router-dom'
import { api } from '@/api/client'
import { useAuth } from '@/hooks/auth'
import { Button, Card, CardContent, CardHeader, CardTitle, Badge } from '@/components/ui'

export default function LoginPage() {
  const { refresh, me } = useAuth()
  const navigate = useNavigate()
  const [busyEmail, setBusyEmail] = useState<string | null>(null)

  const { data, isLoading, error } = useQuery({
    queryKey: ['dev-login-users'],
    queryFn: api.devLoginUsers,
    enabled: me?.is_dev !== false,
  })

  const login = useMutation({
    mutationFn: (email: string) => api.devLogin(email),
    onMutate: (email) => setBusyEmail(email),
    onSettled: () => setBusyEmail(null),
    onSuccess: async () => {
      await refresh()
      navigate('/', { replace: true })
    },
  })

  return (
    <div className="flex min-h-screen items-center justify-center bg-slate-50 p-4 dark:bg-slate-950">
      <Card className="w-full max-w-lg">
        <CardHeader>
          <div className="flex items-center gap-2">
            <img src="/vite.svg" alt="" className="hidden h-6 w-6" />
            <CardTitle>Sign in to LensaData</CardTitle>
          </div>
          <p className="text-sm text-slate-500">
            Metadata Management &amp; Data Governance — dev-mode local login.
          </p>
        </CardHeader>
        <CardContent className="space-y-3">
          {isLoading && <p className="text-sm text-slate-500">Loading users…</p>}
          {error && (
            <p className="text-sm text-red-600">
              Dev login is not available ({(error as Error).message}). Set APP_ENV=development.
            </p>
          )}
          {data?.users.map((u) => (
            <button
              key={u.id}
              disabled={login.isPending}
              onClick={() => login.mutate(u.email)}
              className="flex w-full items-center justify-between rounded-lg border border-slate-200 p-3 text-left transition-colors hover:bg-slate-50 disabled:opacity-50 dark:border-slate-700 dark:hover:bg-slate-800"
            >
              <div>
                <div className="text-sm font-medium">{u.display_name}</div>
                <div className="text-xs text-slate-500">{u.email}</div>
              </div>
              <div className="flex flex-wrap justify-end gap-1">
                {(u.roles?.length ? u.roles : ['no role']).map((r) => (
                  <Badge key={r} variant={r === 'no role' ? 'outline' : 'secondary'}>
                    {r}
                  </Badge>
                ))}
                {busyEmail === u.email && <span className="text-xs text-slate-400">…</span>}
              </div>
            </button>
          ))}
          {login.isError && (
            <p className="text-sm text-red-600">Login failed: {(login.error as Error).message}</p>
          )}
          <div className="pt-2">
            <Button variant="outline" className="w-full" onClick={() => void refresh()}>
              Refresh session
            </Button>
          </div>
        </CardContent>
      </Card>
    </div>
  )
}
