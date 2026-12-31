import { Suspense, useEffect, useState } from 'react'
import { NavLink, Outlet } from 'react-router-dom'
import {
  BarChart3,
  BookMarked,
  BookOpen,
  Compass,
  Database,
  LayoutDashboard,
  Menu,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Settings,
  ShieldCheck,
  Store,
  Sun,
  X,
  GitPullRequest,
  Tags,
  UploadCloud,
  Users,
} from 'lucide-react'
import { useAuth, usePermission, useHasPermissionAnywhere } from '@/hooks/auth'
import { useQuery } from '@tanstack/react-query'
import { CommandPalette } from '@/components/command-palette'
import { api } from '@/api/client'
import { Button, Badge } from '@/components/ui'
import { cn } from '@/lib/utils'

const navItems = [
  { to: '/dashboard', label: 'Dashboard', icon: LayoutDashboard },
  { to: '/explore', label: 'Explore', icon: Compass },
  { to: '/marketplace', label: 'Marketplace', icon: Store },
  { to: '/quality', label: 'Data Quality', icon: BarChart3 },
]

const governItems = [
  { to: '/domains', label: 'Domains', icon: Database },
  { to: '/glossary', label: 'Glossary', icon: BookOpen },
  { to: '/tags', label: 'Tags', icon: Tags },
  { to: '/approvals', label: 'Approvals', icon: GitPullRequest },
]

function navLinkClass(isActive: boolean): string {
  return cn(
    'relative flex items-center gap-3 rounded-md px-3 py-2 text-sm font-medium transition-colors',
    isActive
      ? 'bg-slate-100 text-slate-900 before:absolute before:left-0 before:top-1/2 before:h-5 before:w-0.5 before:-translate-y-1/2 before:rounded-full before:bg-emerald-500 dark:bg-slate-800 dark:text-slate-100'
      : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100',
  )
}

function useTheme() {
  const [dark, setDark] = useState(() => {
    if (typeof window === 'undefined') return false
    return localStorage.getItem('lensadata-theme') === 'dark'
  })
  const toggle = () => {
    const next = !dark
    setDark(next)
    document.documentElement.classList.toggle('dark', next)
    localStorage.setItem('lensadata-theme', next ? 'dark' : 'light')
  }
  return { dark, toggle }
}

export function AppShell() {
  const { me, logout } = useAuth()
  const canAdmin = usePermission('admin:manage')
  const { dark, toggle } = useTheme()
  const [collapsed, setCollapsed] = useState(false)
  const [mobileOpen, setMobileOpen] = useState(false)
  const [paletteOpen, setPaletteOpen] = useState(false)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPaletteOpen((o) => !o)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const roles = me?.roles ?? []
  const canRead = useHasPermissionAnywhere('metadata:read')
  const canIngestRun = useHasPermissionAnywhere('ingestion:run')
  const canIngestAdmin = usePermission('admin:manage')
  const canIngest = canIngestRun || canIngestAdmin
  const approvalsCount = useQuery({
    queryKey: ['approvals-actionable-count'],
    queryFn: () => api.approvals({ actionable_only: true, limit: 1 }),
    enabled: canRead,
    staleTime: 0,
    refetchInterval: 30_000,
    retry: false,
  })
  const actionableCount = approvalsCount.data?.total ?? 0

  return (
    <div className="flex h-screen overflow-hidden bg-slate-50 text-slate-900 dark:bg-slate-950 dark:text-slate-100">
      {/* Sidebar */}
      <aside
        className={cn(
          'fixed inset-y-0 left-0 z-40 flex flex-col border-r border-slate-200 bg-white transition-all duration-200 dark:border-slate-800 dark:bg-slate-900 lg:static',
          collapsed ? 'w-16' : 'w-64',
          mobileOpen ? 'translate-x-0' : '-translate-x-full lg:translate-x-0',
        )}
      >
        <div className="flex h-14 items-center gap-2 border-b border-slate-200 px-4 dark:border-slate-800">
          <ShieldCheck className="h-6 w-6 shrink-0 text-emerald-600" />
          {!collapsed && (
            <div className="min-w-0">
              <div className="truncate text-sm font-bold">LensaData</div>
              <div className="truncate text-[10px] text-slate-500">Metadata & Governance</div>
            </div>
          )}
          <Button
            variant="ghost"
            size="icon"
            className="ml-auto hidden lg:inline-flex"
            onClick={() => setCollapsed((c) => !c)}
            aria-label="Toggle sidebar"
          >
            {collapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="ml-auto lg:hidden"
            onClick={() => setMobileOpen(false)}
            aria-label="Close sidebar"
          >
            <X className="h-4 w-4" />
          </Button>
        </div>

        <nav className="flex-1 space-y-1 overflow-y-auto p-2">
          {navItems.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.to === '/' || item.to === '/dashboard'}
              onClick={() => setMobileOpen(false)}
              className={({ isActive }) => navLinkClass(isActive)}
            >
              <item.icon className="h-4 w-4 shrink-0" />
              {!collapsed && <span className="flex-1">{item.label}</span>}
            </NavLink>
          ))}

          <div className="pt-3">
            {!collapsed && (
              <div className="px-3 pb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400">Govern</div>
            )}
            {governItems.map((item) => (
              <NavLink
                key={item.to}
                to={item.to}
                onClick={() => setMobileOpen(false)}
                className={({ isActive }) => navLinkClass(isActive)}
              >
                <item.icon className="h-4 w-4 shrink-0" />
                {!collapsed && <span className="flex-1">{item.label}</span>}
                {!collapsed && item.to === '/approvals' && actionableCount > 0 && (
                  <span className="rounded-full bg-red-600 px-1.5 py-0.5 text-[10px] font-semibold text-white">{actionableCount}</span>
                )}
              </NavLink>
            ))}
          </div>

          <div className="pt-3">
            {!collapsed && (
              <div className="px-3 pb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400">Settings</div>
            )}
            {canIngest && (
              <NavLink
                to="/settings/ingestion"
                onClick={() => setMobileOpen(false)}
                className={({ isActive }) => navLinkClass(isActive)}
              >
                <UploadCloud className="h-4 w-4 shrink-0" />
                {!collapsed && <span>Ingestion</span>}
              </NavLink>
            )}
            {canAdmin && (
              <NavLink
                to="/settings/users"
                onClick={() => setMobileOpen(false)}
                className={({ isActive }) => navLinkClass(isActive)}
              >
                <Users className="h-4 w-4 shrink-0" />
                {!collapsed && <span>Users</span>}
              </NavLink>
            )}
            <NavLink
              to="/settings"
              end
              onClick={() => setMobileOpen(false)}
              className={({ isActive }) => navLinkClass(isActive)}
            >
              <Settings className="h-4 w-4 shrink-0" />
              {!collapsed && <span>Settings</span>}
            </NavLink>
          </div>

          <div className="pt-3">
            {!collapsed && (
              <div className="px-3 pb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400">Resources</div>
            )}
            <NavLink
              to="/docs"
              onClick={() => setMobileOpen(false)}
              className={({ isActive }) => navLinkClass(isActive)}
            >
              <BookMarked className="h-4 w-4 shrink-0" />
              {!collapsed && <span>Docs</span>}
            </NavLink>
          </div>
        </nav>

        {!collapsed && (
          <div className="border-t border-slate-200 p-3 text-[11px] text-slate-500 dark:border-slate-800">
            LensaData · {me?.is_dev ? 'Dev' : 'Standard'}
          </div>
        )}
      </aside>

      {mobileOpen && (
        <div className="fixed inset-0 z-30 bg-black/40 lg:hidden" onClick={() => setMobileOpen(false)} />
      )}

      {/* Main */}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-14 items-center gap-3 border-b border-slate-200 bg-white px-4 dark:border-slate-800 dark:bg-slate-900">
          <Button
            variant="ghost"
            size="icon"
            className="lg:hidden"
            onClick={() => setMobileOpen(true)}
            aria-label="Open sidebar"
          >
            <Menu className="h-4 w-4" />
          </Button>

          <button
            type="button"
            onClick={() => setPaletteOpen(true)}
            className="relative hidden h-9 max-w-md flex-1 items-center gap-2 rounded-md border border-slate-200 bg-slate-50 px-3 text-left text-sm text-slate-500 hover:bg-slate-100 md:flex dark:border-slate-700 dark:bg-slate-800 dark:hover:bg-slate-700"
            aria-label="Open search"
          >
            <Search className="h-4 w-4 shrink-0 text-slate-400" />
            <span className="flex-1 truncate">Search assets, glossary…</span>
            <kbd className="rounded border border-slate-200 bg-white px-1.5 py-0.5 font-sans text-[10px] text-slate-500 dark:border-slate-600 dark:bg-slate-900">⌘K</kbd>
          </button>

          <div className="ml-auto flex items-center gap-2">
            <Button variant="ghost" size="icon" onClick={toggle} aria-label="Toggle theme">
              {dark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </Button>

            <div className="hidden items-center gap-2 sm:flex">
              {roles.slice(0, 2).map((r) => (
                <Badge key={r} variant="secondary">
                  {r}
                </Badge>
              ))}
              {roles.length > 2 && <Badge variant="outline">+{roles.length - 2}</Badge>}
            </div>

            <div className="flex items-center gap-2 border-l border-slate-200 pl-2 dark:border-slate-700">
              <div className="hidden text-right sm:block">
                <div className="text-xs font-medium">{me?.user.display_name}</div>
                <div className="text-[10px] text-slate-500">{me?.user.email}</div>
              </div>
              <Button variant="outline" size="sm" onClick={() => void logout()}>
                Logout
              </Button>
            </div>
          </div>
        </header>

        <main className="flex-1 overflow-y-auto p-4 md:p-6">
          <Suspense
            fallback={
              <div className="flex h-48 items-center justify-center text-sm text-slate-500">
                Loading…
              </div>
            }
          >
            <Outlet />
          </Suspense>
        </main>
      </div>
      <CommandPalette open={paletteOpen} onClose={() => setPaletteOpen(false)} />
    </div>
  )
}
