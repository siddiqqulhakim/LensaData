import { Link } from 'react-router-dom'
import { ShieldAlert, Compass } from 'lucide-react'

function BackLink() {
  return (
    <Link
      to="/"
      className="inline-flex h-9 items-center justify-center rounded-md bg-slate-900 px-4 text-sm font-medium text-white hover:bg-slate-800 dark:bg-slate-50 dark:text-slate-900"
    >
      Back to dashboard
    </Link>
  )
}

export function ForbiddenPage() {
  return (
    <div className="flex min-h-[60vh] flex-col items-center justify-center gap-3 text-center">
      <ShieldAlert className="h-12 w-12 text-red-500" />
      <h1 className="text-3xl font-bold">403 Forbidden</h1>
      <p className="max-w-md text-sm text-slate-500">
        You do not have permission to view this page. Access is denied by default until an
        administrator grants your role the required permission.
      </p>
      <BackLink />
    </div>
  )
}

export function NotFoundPage() {
  return (
    <div className="flex min-h-[60vh] flex-col items-center justify-center gap-3 text-center">
      <Compass className="h-12 w-12 text-slate-400" />
      <h1 className="text-3xl font-bold">404 Not Found</h1>
      <p className="text-sm text-slate-500">The page you are looking for does not exist.</p>
      <BackLink />
    </div>
  )
}
