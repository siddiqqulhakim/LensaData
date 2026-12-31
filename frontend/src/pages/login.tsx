import { useState } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { AlertCircle, LogIn, ShieldCheck } from 'lucide-react'
import { api } from '@/api/client'
import { useAuth } from '@/hooks/auth'
import { Button, Card, CardContent, CardHeader, CardTitle, Badge } from '@/components/ui'

const OIDC_ERROR_MESSAGES: Record<string, string> = {
  invalid_state: 'Your sign-in session expired or was already used. Please try signing in again.',
  token_invalid: 'Could not verify your identity token with the SSO provider. Please try again or contact your administrator.',
  unauthorized_domain: 'Your email domain is not authorized to access this LensaData workspace.',
  unauthorized_tenant: 'Your organization tenant is not authorized to access this LensaData workspace.',
  inactive_user: 'Your user account is currently inactive. Contact an administrator to restore access.',
  account_conflict: 'Your SSO account conflicts with an existing placeholder or linked record. Contact an administrator.',
  idp_error: 'The identity provider declined or could not complete the sign-in request.',
}

function safeReturnTo(raw: string | null): string {
  if (!raw) return '/'
  const s = raw.trim()
  if (!s.startsWith('/') || s.startsWith('//') || s.includes('\\')) return '/'
  return s
}

export default function LoginPage() {
  const { refresh } = useAuth()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const [busyEmail, setBusyEmail] = useState<string | null>(null)

  const errorCode = searchParams.get('error')
  const errorMessage = errorCode
    ? OIDC_ERROR_MESSAGES[errorCode] ?? 'Sign-in could not be completed. Please try again.'
    : null
  const returnTo = safeReturnTo(searchParams.get('return_to'))

  const providers = useQuery({
    queryKey: ['auth-providers'],
    queryFn: api.authProviders,
    retry: false,
  })

  const oidcEnabled = providers.data?.oidc_enabled ?? false
  const devEnabled = providers.data?.dev_enabled ?? false
  const providerName = providers.data?.oidc_provider_name || 'Snowflake SSO'

  const devUsers = useQuery({
    queryKey: ['dev-login-users'],
    queryFn: api.devUsers,
    enabled: devEnabled,
    retry: false,
  })

  const login = useMutation({
    mutationFn: (email: string) => api.devLogin(email),
    onMutate: (email) => setBusyEmail(email),
    onSettled: () => setBusyEmail(null),
    onSuccess: async () => {
      await refresh()
      navigate(returnTo, { replace: true })
    },
  })

  const startOIDCLogin = () => {
    const qs = returnTo && returnTo !== '/' ? `?return_to=${encodeURIComponent(returnTo)}` : ''
    window.location.assign(`/api/v1/auth/login${qs}`)
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-slate-50 p-4 dark:bg-slate-950">
      <Card className="w-full max-w-lg">
        <CardHeader>
          <div className="flex items-center gap-2">
            <ShieldCheck className="h-6 w-6 text-emerald-600" />
            <CardTitle>Sign in to LensaData</CardTitle>
          </div>
          <p className="text-sm text-slate-500">
            Metadata Management &amp; Data Governance
            {oidcEnabled && !devEnabled ? ' — Single Sign-On' : devEnabled && !oidcEnabled ? ' — dev-mode local login' : ''}
          </p>
        </CardHeader>
        <CardContent className="space-y-4">
          {errorMessage && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2.5 text-sm text-rose-700 dark:border-rose-900 dark:bg-rose-950/30 dark:text-rose-300"
            >
              <AlertCircle className="mt-0.5 h-4 w-4 shrink-0" />
              <span>{errorMessage}</span>
            </div>
          )}

          {providers.isLoading && (
            <p className="text-sm text-slate-500">Loading sign-in options…</p>
          )}

          {providers.isError && (
            <p className="text-sm text-rose-600">
              Unable to load authentication settings ({(providers.error as Error).message}).
            </p>
          )}

          {oidcEnabled && (
            <div className="space-y-2">
              <Button className="h-10 w-full" onClick={startOIDCLogin}>
                <LogIn className="h-4 w-4" /> Sign in with {providerName}
              </Button>
              <p className="text-center text-xs text-slate-500">
                Redirects to your organization&apos;s identity provider (OIDC / PKCE).
              </p>
            </div>
          )}

          {oidcEnabled && devEnabled && (
            <div className="relative py-1">
              <div className="absolute inset-0 flex items-center">
                <span className="w-full border-t border-slate-200 dark:border-slate-700" />
              </div>
              <div className="relative flex justify-center text-xs uppercase">
                <span className="bg-white px-2 text-slate-400 dark:bg-slate-900">
                  or continue in development mode
                </span>
              </div>
            </div>
          )}

          {devEnabled && (
            <div className="space-y-2.5">
              {devUsers.isLoading && <p className="text-sm text-slate-500">Loading dev users…</p>}
              {devUsers.isError && (
                <p className="text-sm text-rose-600">
                  Dev login is not available ({(devUsers.error as Error).message}).
                </p>
              )}
              {devUsers.data?.users.map((u) => (
                <button
                  key={u.id}
                  type="button"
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
                <p className="text-sm text-rose-600">Login failed: {(login.error as Error).message}</p>
              )}
            </div>
          )}

          {!providers.isLoading && !providers.isError && !oidcEnabled && !devEnabled && (
            <p className="text-sm text-amber-700 dark:text-amber-300">
              No authentication provider is enabled. Configure OIDC SSO or enable development mode.
            </p>
          )}

          <div className="pt-1">
            <Button variant="outline" className="w-full" onClick={() => void refresh()}>
              Refresh session
            </Button>
          </div>
        </CardContent>
      </Card>
    </div>
  )
}
