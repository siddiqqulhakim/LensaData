import { lazy, type ReactNode } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { AppShell } from '@/components/layout'
import { hasAnyPermission, NAV_PERMS, useAuth } from '@/hooks/auth'
import { api } from '@/api/client'
import LoginPage from '@/pages/login'
import { NotFoundPage } from '@/pages/errors'

const HomePage = lazy(() => import('@/pages/home'))
const SettingsPage = lazy(() => import('@/pages/settings'))
const DomainsPage = lazy(() => import('@/pages/domains'))
const DiscoverPage = lazy(() => import('@/pages/discover'))
const AssetDetailPage = lazy(() => import('@/pages/asset-detail'))
const GlossaryPage = lazy(() => import('@/pages/glossary'))
const GlossaryDetailPage = lazy(() => import('@/pages/glossary-detail'))
const ApprovalsPage = lazy(() => import('@/pages/approvals'))
const ApprovalDetailPage = lazy(() => import('@/pages/approval-detail'))
const QualityPage = lazy(() => import('@/pages/quality'))
const MarketplacePage = lazy(() => import('@/pages/marketplace'))
const MarketplaceDetailPage = lazy(() => import('@/pages/marketplace-detail'))
const TagsPage = lazy(() => import('@/pages/tags'))
const IngestionPage = lazy(() => import('@/pages/ingestion'))
const PiiGapsPage = lazy(() => import('@/pages/pii-gaps'))
const DuplicatesPage = lazy(() => import('@/pages/duplicates'))
const DocsPage = lazy(() => import('@/pages/docs'))

function RequireAuth({ children }: { children: ReactNode }) {
  const { me, isLoading } = useAuth()
  if (isLoading) {
    return (
      <div className="flex h-screen items-center justify-center text-sm text-slate-500">
        Loading session…
      </div>
    )
  }
  if (!me) return <Navigate to="/login" replace />
  return <>{children}</>
}

/** Smart landing route on "/": sends the user to their first accessible module. */
function LandingRedirect() {
  const { me } = useAuth()
  if (hasAnyPermission(me, NAV_PERMS.dashboard)) return <HomePage />
  if (hasAnyPermission(me, NAV_PERMS.marketplace)) return <Navigate to="/marketplace" replace />
  if (hasAnyPermission(me, NAV_PERMS.explore)) return <Navigate to="/explore" replace />
  if (hasAnyPermission(me, NAV_PERMS.quality)) return <Navigate to="/quality" replace />
  if (hasAnyPermission(me, NAV_PERMS.domains)) return <Navigate to="/domains" replace />
  if (hasAnyPermission(me, NAV_PERMS.glossary)) return <Navigate to="/glossary" replace />
  if (hasAnyPermission(me, NAV_PERMS.tags)) return <Navigate to="/tags" replace />
  if (hasAnyPermission(me, NAV_PERMS.approvals)) return <Navigate to="/approvals" replace />
  if (hasAnyPermission(me, NAV_PERMS.ingestion)) return <Navigate to="/settings/ingestion" replace />
  if (hasAnyPermission(me, NAV_PERMS.settings)) return <Navigate to="/settings" replace />
  return <Navigate to="/docs" replace />
}

/** Legacy /discover/assets/:id (UUID) → resolve FQN → /table/:fqn/schema. */
function LegacyAssetRedirect() {
  const { id } = useParams<{ id: string }>()
  const detail = useQuery({
    queryKey: ['legacy-asset-redirect', id],
    queryFn: () => api.catalogAssetDetail(id!),
    enabled: Boolean(id),
    retry: false,
  })
  if (detail.isLoading) return <div className="p-6 text-sm text-slate-500">Resolving asset…</div>
  if (detail.isError || !detail.data) return <NotFoundPage />
  const fqn = detail.data.asset.fqn || detail.data.asset.asset_key
  return <Navigate to={`/table/${encodeURIComponent(fqn)}/schema`} replace />
}

export function App() {
  return (
    <BrowserRouter>
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route
          element={
            <RequireAuth>
              <AppShell />
            </RequireAuth>
          }
        >
          <Route path="/" element={<LandingRedirect />} />
          <Route path="/dashboard" element={<HomePage />} />
          <Route path="/explore" element={<DiscoverPage />} />
          <Route path="/discover" element={<Navigate to="/explore" replace />} />
          <Route path="/discover/assets/:id" element={<LegacyAssetRedirect />} />

          {/* Table detail (FQN based) */}
          <Route path="/table/:fqn" element={<Navigate to="schema" replace />} />
          <Route path="/table/:fqn/:tab" element={<AssetDetailPage />} />

          <Route path="/domains" element={<DomainsPage />} />
          <Route path="/quality" element={<QualityPage />} />
          <Route path="/marketplace" element={<MarketplacePage />} />
          <Route path="/marketplace/:slug" element={<MarketplaceDetailPage />} />
          <Route path="/marketplace/:slug/:tab" element={<MarketplaceDetailPage />} />
          <Route path="/tags" element={<TagsPage />} />

          <Route path="/glossary" element={<GlossaryPage />} />
          <Route path="/glossary/:id" element={<GlossaryDetailPage />} />
          <Route path="/approvals" element={<ApprovalsPage />} />
          <Route path="/approvals/:id" element={<ApprovalDetailPage />} />
          <Route path="/compliance/pii-gaps" element={<PiiGapsPage />} />
          <Route path="/governance/duplicates" element={<DuplicatesPage />} />

          <Route path="/settings" element={<SettingsPage />} />
          <Route path="/settings/users" element={<Navigate to="/settings?tab=users" replace />} />
          <Route path="/settings/ingestion" element={<IngestionPage />} />
          <Route path="/ingestion" element={<Navigate to="/settings/ingestion" replace />} />
          <Route path="/docs" element={<DocsPage />} />
          <Route path="/docs/:slug" element={<DocsPage />} />

          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
    </BrowserRouter>
  )
}
