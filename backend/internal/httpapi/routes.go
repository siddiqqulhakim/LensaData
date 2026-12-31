package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"lensadata/backend/internal/auth"
)

// Routes registers the complete HTTP API on the given router.
func (s *Server) Routes(r chi.Router, authMW *auth.Middleware) {
	r.Get("/healthz", s.handleHealthz)
	r.Get("/readyz", s.handleReadyz)

	r.Route("/api/v1", func(r chi.Router) {
		r.Route("/auth", func(r chi.Router) {
			r.Get("/providers", s.handleAuthProviders)
			r.Get("/dev-users", s.handleDevUsersList)
			r.Get("/login", s.handleAuthLogin)
			r.Post("/dev-login", s.handleDevLogin)
			r.Get("/callback", s.handleOIDCCallback)
			r.Post("/logout", s.handleLogout)
		})

		// Ingestion uses a service token, not the session cookie.
		if s.ingest != nil {
			r.Post("/ingestion/events", s.ingest.ServeHTTP)
		}
		r.Post("/ingestion/runs/{run_id}/logs", s.handlePostRunLogs)
		r.Post("/ingestion/runs/{run_id}/progress", s.handlePostRunProgress)

		r.Group(func(r chi.Router) {
			r.Use(authMW.Require)
			r.Get("/me", s.handleMe)
			r.Post("/jobs/ping", s.requirePermission("ingestion:run", s.handlePingJob))
			r.Get("/admin/overview", s.requirePermission("admin:manage", s.handleAdminOverview))
			r.Post("/admin/nuke", s.requirePermission("admin:manage", s.handleAdminNuke))
			r.Get("/admin/users", s.requirePermission("admin:manage", s.handleAdminUsers))
			r.Post("/admin/users", s.requirePermission("admin:manage", s.handleAdminUserCreate))
			r.Patch("/admin/users/{id}", s.requirePermission("admin:manage", s.handleAdminUserPatch))
			r.Delete("/admin/users/{id}", s.requirePermission("admin:manage", s.handleAdminUserDelete))
			r.Get("/admin/roles", s.requirePermission("admin:manage", s.handleAdminRoles))
			r.Get("/admin/permissions", s.requirePermission("admin:manage", s.handleAdminPermissions))
			r.Get("/catalog/assets", s.handleCatalogAssets)
			r.Get("/catalog/assets/by-fqn/{fqn}", s.handleCatalogAssetByFQN)
			r.Get("/catalog/assets/{id}", s.handleCatalogAssetDetail)
			r.Get("/catalog/summary", s.handleCatalogSummary)
			r.Get("/glossary/terms", s.handleGlossaryList)
			r.Get("/glossary/terms/{id}", s.handleGlossaryGet)
			r.Post("/glossary/terms", s.handleGlossaryCreate)
			r.Post("/glossary/terms/{id}/propose-update", s.handleGlossaryProposeUpdate)
			r.Post("/glossary/terms/{id}/propose-deprecate", s.handleGlossaryProposeDeprecate)
			r.Post("/glossary/terms/{id}/links", s.handleGlossaryAddLink)
			r.Delete("/glossary/terms/{id}/links/{link_id}", s.handleGlossaryRemoveLink)
			r.Get("/governance/classifications", s.handleListClassifications)
			r.Get("/governance/users", s.handleGovernanceUsers)
			r.Get("/governance/scorecard", s.handleGovernanceScorecard)
			r.Post("/catalog/assets/{id}/governance-requests", s.handleAssetGovernanceRequest)
			r.Get("/approvals", s.handleApprovalsList)
			r.Get("/approvals/{id}", s.handleApprovalDetail)
			r.Post("/approvals/{id}/decision", s.handleApprovalDecision)
			r.Post("/approvals/{id}/cancel", s.handleApprovalCancel)
			r.Get("/catalog/assets/{id}/impact", s.handleAssetImpact)
			r.Post("/catalog/assets/{id}/edits", s.handleAssetEdits)
			r.Get("/quality/assertions", s.handleQualityAssertions)
			r.Post("/quality/assertions", s.handleQualityAssertionCreate)
			r.Get("/quality/summary", s.handleQualitySummary)
			r.Get("/quality/scores", s.handleListDqScores)
			r.Get("/catalog/assets/{id}/quality-summary", s.handleQualitySummaryForAsset)
			r.Get("/catalog/assets/{id}/dq-score", s.handleGetAssetDqScore)
			r.Get("/catalog/assets/{id}/profile", s.handleAssetProfile)
			r.Get("/catalog/assets/{id}/security", s.handleCatalogAssetSecurity)
			r.Get("/catalog/assets/{id}/sample-data", s.handleGetAssetSampleData)
			r.Get("/catalog/assets/{id}/sample-queries", s.handleListAssetSampleQueries)
			r.Post("/catalog/assets/{id}/sample-queries", s.handleCreateAssetSampleQuery)
			r.Patch("/catalog/assets/{id}/sample-queries/{qid}", s.handlePatchAssetSampleQuery)
			r.Delete("/catalog/assets/{id}/sample-queries/{qid}", s.handleDeleteAssetSampleQuery)
			r.Get("/marketplace/products", s.handleListMarketplaceProducts)
			r.Get("/marketplace/products/{slug}", s.handleGetMarketplaceProduct)
			r.Get("/marketplace/products/{slug}/lineage", s.handleGetMarketplaceProductLineage)
			r.Get("/marketplace/products/{slug}/sample-data", s.handleGetMarketplaceProductSampleData)
			r.Get("/admin/domains", s.requirePermission("admin:manage", s.handleAdminDomainsList))
			r.Post("/admin/domains", s.requirePermission("admin:manage", s.handleAdminDomainCreate))
			r.Patch("/admin/domains/{id}", s.requirePermission("admin:manage", s.handleAdminDomainPatch))
			r.Delete("/admin/domains/{id}", s.requirePermission("admin:manage", s.handleAdminDomainDelete))
			r.Post("/admin/users/{id}/bindings", s.requirePermission("admin:manage", s.handleAdminBindingCreate))
			r.Delete("/admin/users/{id}/bindings/{binding_id}", s.requirePermission("admin:manage", s.handleAdminBindingDelete))
			r.Post("/ingestion/dbt/upload", s.handleDbtUpload)
			r.Get("/ingestion/runs", s.handleIngestionRuns)
			r.Get("/ingestion/runs/{run_id}/logs", s.handleListRunLogs)
			r.Get("/ingestion/runs/{run_id}/progress", s.handleGetRunProgress)
			r.Post("/ingestion/runs/{run_id}/retry", s.handleRetryRun)
			r.Get("/services", s.handleListServices)
			r.Post("/services", s.handleCreateService)
			r.Get("/services/{id}", s.handleGetService)
			r.Patch("/services/{id}", s.handlePatchService)
			r.Delete("/services/{id}", s.handleDeleteService)
			r.Post("/services/test", s.handleTestServiceConfig)
			r.Post("/services/{id}/test", s.handleTestService)
			r.Post("/services/{id}/run", s.handleRunService)
			r.Get("/tag-groups", s.handleListTagGroups)
			r.Post("/tag-groups", s.handleCreateTagGroup)
			r.Patch("/tag-groups/{id}", s.handlePatchTagGroup)
			r.Delete("/tag-groups/{id}", s.handleDeleteTagGroup)
			r.Get("/tags", s.handleListTags)
			r.Post("/tags", s.handleCreateTag)
			r.Patch("/tags/{id}", s.handlePatchTag)
			r.Delete("/tags/{id}", s.handleDeleteTag)
			r.Post("/catalog/assets/{id}/tags", s.handleAssetTagAssign)
			r.Delete("/catalog/assets/{id}/tags/{tag_id}", s.handleAssetTagUnassign)
		})
	})

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, http.StatusNotFound, "not_found", "Route not found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed")
	})
}
