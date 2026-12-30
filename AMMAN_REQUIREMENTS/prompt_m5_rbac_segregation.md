# Prompt Eksekusi — LensaData Milestone 5: RBAC & Segregasi Akses 5 Persona (Go-Live Gate)

> **Dokumen acuan:** `AMMAN_REQUIREMENTS/requirements.md` (§8 — Milestone 5).
> **Prasyarat:** Milestone 0–4 (`00021`–`00025`) sudah selesai dan lulus test.
> **Menutup kebutuhan:** **#6 (penuh)**, **#10 (penuh)**, dan finalisasi akses **#3 (penuh)**.
>
> **Keputusan terkunci (tidak perlu ditanyakan ulang):**
> - **Ubah role `viewer` menjadi setara *Business User*** (display label UI: **`Business User`**) → **Marketplace ONLY**, Catalog **`403 Forbidden`**.
> - **Beri display label `Developer`** pada role `data_engineer` (nama internal DB tetap `data_engineer` agar tidak merusak binding/seed/test lama).
> - **User baru SSO tanpa role binding (`norole@`):** langsung boleh mengakses **Marketplace `public`** (read-only), tetapi **Catalog, Quality, Glossary, Tags, Approvals, Security, Sample Data, Ingestion, dan Admin tetap `403 Forbidden`** sampai admin memberikan role binding.
> - **Tidak ada hardcoded bypass untuk `admin`** — semua keputusan akses melalui `authz.Can(user, permission, domainID)`.

---

## 1. Aturan Wajib & Konvensi Repo

1. **Default-deny ketat pada seluruh permukaan Catalog/Govern/Ingestion/Admin.**
2. **Jangan ubah nama slug role DB existing** (`viewer`, `data_engineer`, `custodian`, `data_steward`, `data_owner`, `admin`) agar migrasi & test lama tetap stabil; tampilkan label ramah lewat helper mapping di frontend/DTO (`persona_label`).
3. **OpenAPI tunggal:** perbarui `api/openapi.yaml` lalu jalankan `cd frontend && npm run generate:api`.
4. **sqlc:** jalankan `sqlc generate` dari `backend/db` bila menambah/mengubah query SQL.
5. **No native `<select>`** di frontend.
6. **Perbarui test lama yang sebelumnya mengasumsikan `viewer@` boleh membaca Catalog** — sekarang ekspektasi resminya adalah **`403 Forbidden`** di Catalog dan **`200 OK`** di Marketplace `public`!

---

## 2. Database — Migrasi `00026_rbac_marketplace_segregation.sql`

Buat `backend/db/migrations/00026_rbac_marketplace_segregation.sql` (idempotent + `-- +goose Down`):

### 2.1 Tambah Permission Baru
```sql
INSERT INTO permissions (code, description) VALUES
    ('marketplace:read', 'Browse and view published Data Products in Marketplace'),
    ('catalog:read', 'Access Snowflake & dbt technical catalog, lineage, quality, glossary, security and sample data')
ON CONFLICT (code) DO NOTHING;
```

### 2.2 Perbarui Mapping `role_permissions`
Matriks final yang wajib diterapkan oleh migrasi:

| Persona (Label UI) | Role DB | `marketplace:read` | `catalog:read` | `metadata:read` | `metadata:write` | `glossary:approve` | `ingestion:run` | `admin:manage` |
|---|---|---|---|---|---|---|---|---|
| **Business User** | `viewer` | ✅ | ❌ | **❌ (dicabut!)** | ❌ | ❌ | ❌ | ❌ |
| **Developer** | `data_engineer` | ✅ | ✅ | ✅ | ✅ | ❌ | ✅ | ❌ |
| **Custodian** | `custodian` | ✅ | ✅ | ✅ | ✅ | ❌ | ✅ | ❌ |
| **Data Steward** | `data_steward` | ✅ | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ |
| **Data Owner** | `data_owner` | ✅ | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ |
| **Admin** | `admin` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |

SQL inti:
```sql
-- Cabut akses catalog/metadata dari viewer (kini Business User = Marketplace only)
DELETE FROM role_permissions
WHERE role_id = (SELECT id FROM roles WHERE name = 'viewer')
  AND permission_id IN (SELECT id FROM permissions WHERE code IN ('metadata:read', 'catalog:read'));

-- Berikan marketplace:read ke semua role
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
CROSS JOIN permissions p
WHERE p.code = 'marketplace:read'
  AND r.name IN ('viewer', 'custodian', 'data_engineer', 'data_steward', 'data_owner', 'admin')
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Berikan catalog:read ke role teknis & governance (BUKAN viewer)
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
CROSS JOIN permissions p
WHERE p.code = 'catalog:read'
  AND r.name IN ('custodian', 'data_engineer', 'data_steward', 'data_owner', 'admin')
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Perbarui deskripsi role agar jelas di UI Settings → Users
UPDATE roles SET description = 'Business User: view published Data Products in Marketplace only' WHERE name = 'viewer';
UPDATE roles SET description = 'Developer: builds, explores, and ingests metadata and catalog assets' WHERE name = 'data_engineer';
```

---

## 3. Backend Go — Enforcement Segregasi Akses

### 3.1 Audit & Perketat Pengecekan `catalog:read` di SEMUA 4 File Handler Backend
> **KRITIS (Hasil audit codebase):** `"metadata:read"` saat ini **tidak** hanya dicek di `catalog.go`, melainkan tersebar di **4 file**:
> 1. `backend/internal/httpapi/catalog.go` (`catalogScopeFor`, `requireCatalogAccess` — 7 titik)
> 2. `backend/internal/httpapi/governance.go` (`readableDomains()` di baris 891 + pengecekan di baris 286, 858, 918, 1220 — 7 titik)
> 3. `backend/internal/httpapi/fase3.go` (baris 72, 901, 1067 — 3 titik)
> 4. `backend/internal/httpapi/services.go` (baris 119 — `GET /services`, `GET /services/{id}`)
> *(Catatan: `tags.go` memanggil `requireCatalogAccess`, sehingga otomatis ikut terlindungi begitu `catalogScopeFor` diubah.)*

- Buat helper tunggal (mis. `catalogScopeFor` & `readableDomains` keduanya mengecek **`catalog:read`**), dan refactor seluruh 4 file di atas agar tidak ada lagi handler catalog/governance/quality/services yang meloloskan role tanpa `catalog:read`!
- Pastikan **seluruh** endpoint berikut menolak `viewer@` (Business User) dan `norole@` dengan **`403 Forbidden`**:
  - `/api/v1/catalog/assets`, `/by-fqn/{fqn}`, `/{id}`, `/summary`, `/{id}/impact`, `/{id}/profile`, `/{id}/quality-summary`, `/{id}/security`, `/{id}/sample-data`, `/{id}/sample-queries`, `/{id}/dq-score`, `/{id}/edits`
  - `/api/v1/quality/assertions`, `/quality/summary`, `/quality/scores`
  - `/api/v1/glossary/terms*`
  - `/api/v1/tag-groups*`, `/api/v1/tags*`
  - `/api/v1/approvals*`
  - `/api/v1/governance/classifications`, `/governance/users`, `/governance/scorecard`
  - `/api/v1/services` (GET — wajib `catalog:read` atau `ingestion:run` atau `admin:manage`)
  - `/api/v1/ingestion/runs`, `/ingestion/runs/{run_id}/logs`, `/ingestion/runs/{run_id}/progress`, `/ingestion/runs/{run_id}/retry`, `/ingestion/dbt/upload` (wajib `ingestion:run` atau `admin:manage` — tolak `norole@`, `viewer@`, `steward@`, `owner@` dengan `403`!)
- Pertahankan enforcement domain-scoped untuk `data_owner` & `data_steward` (`mining` tidak boleh baca `processing`).
- Catat `audit_logs` saat akses ditolak (`action = "authz.access_denied"`, `resource_type = "api_route"`, `resource_id = r.URL.Path`, metadata `{method, user_roles}`) — buat helper ringan tanpa spam untuk health/polling.

### 3.2 Endpoint Marketplace (`backend/internal/httpapi/marketplace.go`)
- User terautentikasi dengan **`marketplace:read`** ATAU **user SSO baru tanpa role binding** (`len(user.Subject.Bindings) == 0`):
  - Boleh mengakses `GET /api/v1/marketplace/products` dan `/{slug}`, `/{slug}/lineage`, `/{slug}/sample-data` **khusus untuk produk `state='PUBLISHED'`, `deleted_in_source_at IS NULL`, dan `visibility='public'`**.
  - Produk `visibility='internal'` boleh diakses user dengan role binding (`marketplace:read`).
  - Produk `visibility='restricted'` dan `state!='PUBLISHED'` **hanya** boleh diakses user dengan `catalog:read` (domain-scoped atau global).
- Catat perbedaan tersebut secara eksplisit dengan helper `marketplaceAccessFor(user)` yang jelas dan mudah di-test!

### 3.3 Perluas `GET /api/v1/me` (`backend/internal/httpapi/handlers.go`)
Tambahkan objek **`capabilities`** pada response `/api/v1/me`:
```json
{
  "capabilities": {
    "can_access_marketplace": true,
    "can_access_catalog": false,
    "can_manage_ingestion": false,
    "can_admin": false,
    "default_route": "/marketplace"
  }
}
```
- `can_access_marketplace`: `true` bila user punya `marketplace:read` (global/domain) **atau** tidak punya role binding sama sekali (sesuai keputusan terkunci).
- `can_access_catalog`: `true` bila user punya `catalog:read` di setidaknya satu domain atau global.
- `can_manage_ingestion`: `true` bila `ingestion:run` atau `admin:manage`.
- `can_admin`: `true` bila `admin:manage`.
- `default_route`: `"/dashboard"` jika `can_access_catalog`, selain itu `"/marketplace"`.
- Tambahkan juga helper label persona pada `role_bindings` atau frontend (`roleDisplayLabel`: `viewer` → `"Business User"`, `data_engineer` → `"Developer"`, `custodian` → `"Custodian"`, `data_steward` → `"Data Steward"`, `data_owner` → `"Data Owner"`, `admin` → `"Admin"`).

### 3.4 Perbarui `api/openapi.yaml` + Regenerate `schema.d.ts`
Tambahkan `capabilities` pada `MeResponse` dan update deskripsi error `403` pada endpoint catalog. Jalankan `cd frontend && npm run generate:api`.

---

## 4. Frontend React (`frontend/src/`)

### 4.1 Helper Persona & Hooks (`frontend/src/hooks/auth.tsx` & `frontend/src/lib/badges.ts`)
- Tambah `useCapabilities()` yang membaca `me.capabilities`.
- Tambah `roleLabel(roleName)`:
  - `viewer` → `'Business User'`
  - `data_engineer` → `'Developer'`
  - `data_steward` → `'Data Steward'`
  - `data_owner` → `'Data Owner'`
  - `custodian` → `'Custodian'`
  - `admin` → `'Admin'`
- Terapkan `roleLabel` di topbar badge, `/settings/users`, dan dropdown Assign Role.

### 4.2 Route Guards (`frontend/src/App.tsx`)
- Redirect `/` ke `me.capabilities.default_route` (`/marketplace` untuk Business User / user baru SSO; `/dashboard` untuk role catalog).
- Bungkus **semua** route Catalog/Governance dengan guard `RequireCatalogAccess` (`capabilities.can_access_catalog === true`, selain itu render `ForbiddenPage` dengan tombol **"Go to Marketplace"**):
  - `/dashboard`, `/explore`, `/table/:fqn/:tab`, `/domains`, `/quality`, `/tags`, `/glossary`, `/glossary/:id`, `/approvals`, `/approvals/:id`.
- `/marketplace`, `/marketplace/:slug`, `/marketplace/:slug/:tab` terbuka bagi seluruh user login yang memenuhi `can_access_marketplace`.
- `/settings` wajib guard (minimal `can_admin` atau `can_manage_ingestion` — tolak Business User/`norole@` dengan `ForbiddenPage`!).
- `/settings/ingestion` wajib `can_manage_ingestion` (`ingestion:run` atau `admin:manage`).
- `/settings/users` wajib `can_admin` (`admin:manage`).

### 4.3 Sidebar (`frontend/src/components/layout.tsx`) & Command Palette
- **Business User (`viewer`) / No Role:** sidebar **hanya** menampilkan **Marketplace** (+ tombol profil/logout di topbar).
- **Data Owner / Data Steward:** Marketplace, Dashboard, Explore, Domains, Data Quality, Glossary, Tags, Approvals.
- **Developer (`data_engineer`) / Custodian:** semua di atas + Settings → Ingestion.
- **Admin:** semua menu termasuk Settings → Users / Application / Ingestion.
- **Command Palette (`Cmd/Ctrl+K`):**
  - Jika `can_access_catalog === false`, **jangan** panggil `/api/v1/catalog/assets` atau `/api/v1/glossary/terms` — cari **hanya** `/api/v1/marketplace/products`.
- **Marketplace Detail (`marketplace-detail.tsx`):** tombol **"Open in Catalog"** tampil **hanya** bila `capabilities.can_access_catalog === true`.

---

## 5. Pengujian & Verifikasi (Wajib Lulus)

### 5.1 Integration Test Matriks 5 Persona (`backend/internal/integration/rbac_segregation_test.go`)
Uji setiap sel matriks berikut dan pastikan semuanya lulus:

| Endpoint / Aksi | `norole@` (SSO baru) | `viewer@` (Business User) | `steward@` (`mining`) | `owner@` (`mining`) | `engineer@` (Developer) | `admin@` |
|---|---|---|---|---|---|---|
| `GET /marketplace/products` (`public`) | **200** | **200** | 200 | 200 | 200 | 200 |
| `GET /marketplace/products/:restricted` | **403/404** | **403/404** | 200 (`mining`) | 200 (`mining`) | 200 | 200 |
| `GET /catalog/assets` | **403** | **403** | 200 (`mining` saja) | 200 (`mining` saja) | 200 | 200 |
| `GET /catalog/assets/:processing` | **403** | **403** | **403** | **403** | 200 | 200 |
| `GET /catalog/assets/:id/security` | **403** | **403** | 200 (`mining`) | 200 (`mining`) | 200 | 200 |
| `GET /catalog/assets/:id/sample-data` | **403** | **403** | 200 (`mining`) | 200 (`mining`) | 200 | 200 |
| `GET /quality/scores` | **403** | **403** | 200 (`mining`) | 200 (`mining`) | 200 | 200 |
| `GET /glossary/terms` | **403** | **403** | 200 | 200 | 200 | 200 |
| `POST /catalog/assets/:id/edits` | **403** | **403** | 200 (`pending_owner`) | 200 (`applied`) | 200 (`pending_owner`) | 200 (`applied`) |
| `POST /services/:id/run` & `/ingestion/runs/:id/retry` | **403** | **403** | **403** | **403** | **202** | **202** |
| `GET /ingestion/runs` & `.../progress` & `.../logs` | **403** | **403** | **403** | **403** | **200** | **200** |
| `GET /admin/users` / `POST /admin/nuke` | **403** | **403** | **403** | **403** | **403** | **200** |

Verifikasi juga `GET /api/v1/me` mengembalikan `capabilities` dan `default_route` yang akurat untuk ke-6 akun di atas.

### 5.2 Perbarui Test Lama & Jalankan Full Regression
- Audit dan perbarui seluruh **7 file test integrasi lama** yang memakai `viewer@lensadata.local` (total 22 titik) bila sebelumnya mengharapkan `200` pada endpoint catalog/governance/services — kini ekspektasi resminya adalah **`403 Forbidden`** di Catalog dan **`200 OK`** di Marketplace `public`:
  1. `backend/internal/integration/catalog_test.go`
  2. `backend/internal/integration/fase36_test.go`
  3. `backend/internal/integration/fase4a_test.go`
  4. `backend/internal/integration/fase4c_test.go`
  5. `backend/internal/integration/governance_test.go`
  6. `backend/internal/integration/integration_test.go`
  7. `backend/internal/integration/nuke_test.go` *(pastikan `TestNukeAssetsTx_Rollback` tetap lulus dengan tambahan `marketplace:read` & `catalog:read` pada role `admin`!)*
- Jalankan **seluruh** suite:
  - Worker: `pytest` di Docker.
  - Backend: `go vet ./... && go test -count=1 ./...` di Docker.
  - Frontend: `npm run lint && npx tsc --noEmit && npm run build` di Docker.

---

## 6. Checklist DoD

- [ ] Migrasi `00026_rbac_marketplace_segregation.sql` berjalan bersih (up/down).
- [ ] Role `viewer` tidak lagi memiliki `metadata:read`/`catalog:read` dan tampil sebagai **Business User**.
- [ ] Role `data_engineer` tampil sebagai **Developer**.
- [ ] User tanpa binding (`norole@` / SSO baru) dapat melihat Marketplace `public`, ditolak `403` di seluruh endpoint Catalog.
- [ ] Matriks test 6 akun × 11 endpoint lulus 100%.
- [ ] Frontend sidebar, redirect `/`, Command Palette, dan `ForbiddenPage` sesuai persona.
- [ ] `api/openapi.yaml` + `schema.d.ts` sinkron.
- [ ] Perbarui status M5 di `AMMAN_REQUIREMENTS/requirements.md` dan catat ringkasan akhir seluruh M0–M5 di `MEMORY.md` & `README.md`.
