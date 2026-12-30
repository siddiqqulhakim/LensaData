import type { ReactNode } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { AppShell } from '@/components/layout'
import { useAuth, usePermission } from '@/hooks/auth'
import { api } from '@/api/client'
import LoginPage from '@/pages/login'
import HomePage from '@/pages/home'
import SettingsPage from '@/pages/settings'
import SettingsUsersPage from '@/pages/settings-users'
import DomainsPage from '@/pages/domains'
import DiscoverPage from '@/pages/discover'
import AssetDetailPage from '@/pages/asset-detail'
import GlossaryPage from '@/pages/glossary'
import GlossaryDetailPage from '@/pages/glossary-detail'
import ApprovalsPage from '@/pages/approvals'
import ApprovalDetailPage from '@/pages/approval-detail'
import QualityPage from '@/pages/quality'
import MarketplacePage from '@/pages/marketplace'
import MarketplaceDetailPage from '@/pages/marketplace-detail'
import TagsPage from '@/pages/tags'
import IngestionPage from '@/pages/ingestion'
import { ForbiddenPage, NotFoundPage } from '@/pages/errors'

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

function RequirePermission({ permission, children }: { permission: string; children: ReactNode }) {
  const allowed = usePermission(permission)
  if (!allowed) return <ForbiddenPage />
  return <>{children}</>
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
          <Route path="/" element={<HomePage />} />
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

          <Route path="/settings" element={<SettingsPage />} />
          <Route
            path="/settings/users"
            element={
              <RequirePermission permission="admin:manage">
                <SettingsUsersPage />
              </RequirePermission>
            }
          />
          <Route path="/settings/ingestion" element={<IngestionPage />} />
          <Route path="/ingestion" element={<Navigate to="/settings/ingestion" replace />} />

          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
    </BrowserRouter>
  )
}