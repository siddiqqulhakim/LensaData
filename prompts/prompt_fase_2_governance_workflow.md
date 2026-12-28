Bangun **Fase 2 — Inti Data Governance & Approval Workflow** di repositori `LensaData` (`C:\Users\msid9228\IdeaProjects\LensaData`).

> **Prasyarat wajib:** Baca `MEMORY.md` terlebih dahulu (mencakup Fase 0, Fase 1A dbt ingestion, dan Fase 1A+ Lineage Explorer). Patuhi semua konvensi & gotcha yang ada (`sqlc.yaml` di `backend/db/`, `//go:embed` schema jika disentuh, `api/openapi.yaml` → `npm run generate:api`, `src/lib/badges.ts`, default-deny RBAC, dan verifikasi penuh di Docker).
>
> **Batasan lingkup (JANGAN dibangun di Fase 2):** menu Ingestion Management UI, Snowflake connector, Data Quality/Assertions suite, Data Marketplace/Access Request, maupun OIDC.

## 1. Tujuan Fase 2
Mengaktifkan lapisan tata kelola data inti di atas katalog yang sudah ada:
1. **Business Glossary** (definisi bisnis resmi, sinonim, versi, dan tautan ke tabel/kolom di `catalog_assets`/`catalog_columns`).
2. **Ownership, Tiering & Certification** pada aset katalog (`owner`, `steward`, `tier_1/2/3`, `verified`/`deprecated`).
3. **Classification & Tags** (khususnya `pii`, `confidential`, `internal`, `public`, `restricted`) + **propagasi klasifikasi otomatis** lewat lineage yang sudah tersedia.
4. **Approval Workflow 2-Tahap (`data_steward` → `data_owner`)** dengan perlindungan *optimistic locking* (`base_version`), validasi server-side ketat, dan **Audit Trail** penuh.
5. **Governance Scorecard** (metrik kelengkapan & kepatuhan metadata per domain).

## 2. Migrasi Database (`backend/db/migrations/00006_governance_core.sql`)
Buat migrasi `goose` yang bersih dan *idempotent* (plus seed awal `classifications` & permission tambahan bila diperlukan):

1. **Perluas `catalog_assets`** (`ALTER TABLE ... ADD COLUMN IF NOT EXISTS`):
   - `certification_status TEXT NOT NULL DEFAULT 'none'` (`none` | `verified` | `deprecated`)
   - `tier TEXT NULL` (`tier_1` | `tier_2` | `tier_3`)
   - `owner_user_id UUID NULL REFERENCES users(id)`
   - `steward_user_id UUID NULL REFERENCES users(id)`
2. **`business_glossary_terms`**:
   - `id UUID PK`, `slug TEXT UNIQUE NOT NULL`, `name TEXT NOT NULL`, `definition TEXT NOT NULL`, `synonyms TEXT[] NOT NULL DEFAULT '{}'`, `domain_id UUID NOT NULL REFERENCES domains(id)`, `status TEXT NOT NULL DEFAULT 'draft'` (`draft` | `pending_approval` | `approved` | `deprecated` | `archived`), `owner_user_id UUID NULL REFERENCES users(id)`, `steward_user_id UUID NULL REFERENCES users(id)`, `version INT NOT NULL DEFAULT 1`, `created_by UUID NULL REFERENCES users(id)`, `created_at TIMESTAMPTZ`, `updated_at TIMESTAMPTZ`.
   - Index: `domain_id`, `status`, trigram pada `name`/`slug`, dan **ParadeDB BM25** `USING paradedb (name, definition, slug, synonyms)` (gunakan operator `|||`, tanpa `key_field` sesuai gotcha `MEMORY.md`).
3. **`asset_glossary_links`**:
   - `id UUID PK`, `term_id UUID NOT NULL REFERENCES business_glossary_terms(id) ON DELETE CASCADE`, `asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE`, `column_name TEXT NULL`, `created_by UUID NULL REFERENCES users(id)`, `created_at TIMESTAMPTZ`.
   - Unique index: `(term_id, asset_id, COALESCE(column_name, ''))`.
4. **`classifications`** (seed idempotent `ON CONFLICT DO NOTHING`):
   - `id UUID PK`, `code TEXT UNIQUE NOT NULL`, `name TEXT NOT NULL`, `description TEXT`, `severity INT NOT NULL`, `color_key TEXT NOT NULL`.
   - Seed 5 nilai: `public` (0), `internal` (1), `confidential` (2), `restricted` (3), `pii` (4).
5. **`asset_classifications`**:
   - `id UUID PK`, `asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE`, `column_name TEXT NULL`, `classification_id UUID NOT NULL REFERENCES classifications(id)`, `source TEXT NOT NULL DEFAULT 'manual'` (`manual` | `propagated`), `propagated_from_asset_id UUID NULL REFERENCES catalog_assets(id) ON DELETE SET NULL`, `created_by UUID NULL REFERENCES users(id)`, `created_at TIMESTAMPTZ`.
   - Unique index: `(asset_id, COALESCE(column_name, ''), classification_id, source)`.
6. **`approval_requests`**:
   - `id UUID PK`, `request_type TEXT NOT NULL` (`glossary_create` | `glossary_update` | `glossary_deprecate` | `asset_certification` | `asset_ownership` | `classification_change`), `target_type TEXT NOT NULL` (`glossary_term` | `catalog_asset`), `target_id UUID NULL`, `domain_id UUID NOT NULL REFERENCES domains(id)`, `status TEXT NOT NULL DEFAULT 'pending_steward'` (`pending_steward` | `pending_owner` | `approved` | `rejected` | `cancelled`), `base_version INT NULL`, `payload JSONB NOT NULL`, `requested_by UUID NOT NULL REFERENCES users(id)`, `decided_at TIMESTAMPTZ NULL`, `created_at TIMESTAMPTZ`, `updated_at TIMESTAMPTZ`.
   - Index pada `(domain_id, status)`, `(requested_by)`, `(target_type, target_id)`.
7. **`approval_steps`**:
   - `id UUID PK`, `request_id UUID NOT NULL REFERENCES approval_requests(id) ON DELETE CASCADE`, `step_order INT NOT NULL`, `required_role TEXT NOT NULL` (`data_steward` | `data_owner`), `status TEXT NOT NULL DEFAULT 'pending'` (`pending` | `approved` | `rejected` | `skipped`), `decided_by UUID NULL REFERENCES users(id)`, `comment TEXT`, `decided_at TIMESTAMPTZ NULL`, `UNIQUE (request_id, step_order)`.

Tambahkan query di `backend/db/queries/governance.sql` dan jalankan `sqlc generate` dari `backend/db` (ingat: cast `array_agg(...)` ke `::text[]`, dan hindari nama parameter `limit`/`offset` — pakai `lim`/`off`).

## 3. Aturan Bisnis Approval Workflow (Anti-Celah)
Rancang aturan eksplisit dan uji di integration test:
1. **Urutan 2-tahap berdasarkan *role* nyata di domain tersebut** (karena `data_steward` dan `data_owner` berbagi permission `glossary:approve` di Fase 0):
   - **Step 1 (`data_steward`):** hanya user dengan binding role `data_steward` (global atau di `domain_id` tiket) atau `admin` global yang boleh memutuskan Step 1.
   - **Step 2 (`data_owner`):** hanya user dengan binding role `data_owner` (global atau di `domain_id` tiket) atau `admin` global yang boleh memutuskan Step 2.
2. **Validasi wajib di server:** tolak field kosong (mis. `name`/`definition` glossary), slug duplikat, atau *no-op edit* (tidak ada perubahan nilai dari state saat ini) dengan `422 validation_error`.
3. **Optimistic locking (`base_version`):** untuk `glossary_update`, wajib kirim `base_version`; jika saat approve versi record di DB sudah berubah, tolak dengan `409 conflict` agar edit lama tidak menimpa edit baru.
4. **Satu tiket aktif per target:** cegah dua `approval_requests` berstatus `pending_*` untuk `target_id` + `request_type` yang sama (`409 conflict`).
5. **Cancellation tidak mengunci record:** pembuat tiket **atau** `admin` global boleh membatalkan (`cancel`) tiket `pending_*` agar record tidak pernah terkunci bila pengaju dinonaktifkan.
6. **Transaksional penuh & Audit Trail:** saat Step 2 di-`approve`, perubahan diterapkan ke tabel target (`business_glossary_terms` / `catalog_assets` / `asset_classifications`), `version` dinaikkan (`+1` untuk glossary), status tiket jadi `approved`, dan setiap aksi (`create`, `approve`, `reject`, `cancel`, `link`, `propagate`) dicatat di `audit_logs`.
7. **Klasifikasi propagasi otomatis (berbasis lineage):** saat klasifikasi dengan `severity >= 2` (mis. `confidential`/`restricted`/`pii`) disetujui atau ditambahkan ke aset/kolom, sediakan propagasi idempotent ke aset/kolom hilir via `lineage_column_edges` (untuk level kolom) dan `lineage_edges` (untuk level aset) dengan `source = 'propagated'` dan `propagated_from_asset_id`. Jangan menimpa klasifikasi `manual`.

## 4. Kontrak API (`api/openapi.yaml` + Regenerate TypeScript)
Perbarui `api/openapi.yaml` lalu jalankan `cd frontend && npm run generate:api`:
- **Glossary:**
  - `GET /api/v1/glossary/terms` (`q`, `domain`, `status`, `limit`, `offset`, scoped by `metadata:read`)
  - `GET /api/v1/glossary/terms/{id}` (detail term + daftar aset/kolom terhubung + riwayat singkat/pending approval)
  - `POST /api/v1/glossary/terms` (`metadata:write` di domain → buat tiket `glossary_create` *atau* simpan sebagai `draft`)
  - `POST /api/v1/glossary/terms/{id}/propose-update` (`metadata:write` + `base_version` → buat tiket `glossary_update`)
  - `POST /api/v1/glossary/terms/{id}/links` & `DELETE /api/v1/glossary/terms/{id}/links/{link_id}` (`metadata:write`)
- **Governance pada Aset Katalog:**
  - `GET /api/v1/governance/classifications` (list 5 klasifikasi)
  - `GET /api/v1/governance/users` (list user ringkas untuk dropdown owner/steward, hanya bagi user yang punya `metadata:write` atau `glossary:approve`)
  - `POST /api/v1/catalog/assets/{id}/governance-requests` (`metadata:write` di domain aset → buat tiket `asset_certification`, `asset_ownership`, atau `classification_change`)
  - Perluas `GET /api/v1/catalog/assets/{id}` agar menyertakan `certification_status`, `tier`, `owner`, `steward`, `classifications[]` (dengan `source: manual|propagated`), dan `glossary_terms[]`.
- **Approval Workflow:**
  - `GET /api/v1/approvals` (`status`, `domain`, `mine`, `actionable_only`, `limit`, `offset`) — hanya menampilkan tiket di domain yang boleh dibaca user.
  - `GET /api/v1/approvals/{id}` (detail tiket + langkah Step 1 & Step 2 + diff ringkas payload vs nilai saat ini)
  - `POST /api/v1/approvals/{id}/decision` (`{decision: "approve"|"reject", comment?: string}`)
  - `POST /api/v1/approvals/{id}/cancel` (pembuat tiket atau `admin`)
- **Governance Scorecard:**
  - `GET /api/v1/governance/scorecard` (scoped ke domain yang bisa dibaca user: `% ber-deskripsi`, `% ber-owner`, `% ber-steward`, `% verified`, `pii_assets_count`, `approved_terms_count`, `pending_approvals_count`).

Gunakan envelope `WriteError` standar (tambahkan kode `conflict` HTTP `409` bila belum ada) dan structured logging `slog` dengan `request_id`.

## 5. Frontend (`frontend/`)
Pertahankan desain modern light/dark + gunakan helper warna terpusat di `src/lib/badges.ts` (tambahkan warna untuk `certification_status`, `tier`, `classification`/PII, `glossary_status`, dan `approval_status`):
1. **Aktifkan menu `Glossary`** (`/glossary` & `/glossary/:id`):
   - Daftar istilah dengan pencarian BM25, filter domain & status, serta tombol **Ajukan Istilah Baru** (form modal/drawer dengan validasi).
   - Halaman detail term: definisi, sinonim, versi, status, owner/steward, tombol **Ajukan Perubahan**, dan daftar **Linked Assets & Columns** (bisa tambah/hapus link ke aset katalog).
2. **Perluas `/discover` & `/discover/assets/:id`:**
   - Tampilkan badge `certification_status` (`verified`/`deprecated`), `tier`, dan `PII` pada daftar aset di `/discover`.
   - Di halaman detail aset, tambahkan tab **Governance**: info `owner`, `steward`, `tier`, `certification_status`, daftar klasifikasi (`manual` vs `propagated`), linked Glossary Terms, serta tombol **Ajukan Perubahan Governance** (membuat approval request).
3. **Tambah menu `Approvals`** (`/approvals` + `/approvals/:id` dan badge angka *actionable pending* di sidebar):
   - Filter tab: *Perlu Tindakan Saya*, *Pengajuan Saya*, *Semua*.
   - Detail tiket menampilkan Stepper `Step 1: Data Steward` → `Step 2: Data Owner`, perbandingan nilai lama vs usulan, dan tombol **Approve / Reject (wajib alasan saat reject) / Cancel** sesuai hak aktor.
4. **Governance Scorecard di Dashboard (`/`):**
   - Tambahkan blok kartu metrik kelengkapan tata kelola dari `/api/v1/governance/scorecard` (persentase ber-deskripsi, ber-owner, ter-sertifikasi, jumlah PII, istilah disetujui, dan tiket pending).

## 6. Verifikasi & Automated Tests (Docker)
Jalankan seluruh verifikasi di dalam Docker:
1. `docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build` → migrasi `00006_governance_core.sql` berjalan mulus dan semua service *healthy*.
2. **Backend integration tests (`internal/integration/governance_test.go`):**
   - Alur penuh Glossary: `engineer@` mengajukan `glossary_create` → `viewer@`/`norole@` ditolak `403` saat approve → `steward@` (mining) approve Step 1 → status jadi `pending_owner` → `steward@` coba approve Step 2 ditolak `403` → `owner@` (mining) approve Step 2 → term resmi `approved` (muncul di `/glossary/terms`).
   - Optimistic locking: dua usulan `glossary_update` berurutan, usulan dengan `base_version` usang ditolak `409`.
   - `cancel` tiket oleh pembuat dan oleh `admin` berhasil; `steward@` di domain lain (`processing`) ditolak `403`.
   - Propagasi klasifikasi `pii` dari `raw_orders` / `stg_orders` → `fct_orders` lewat lineage (hasil `source='propagated'`, idempotent saat diulang, tidak menimpa `manual`).
   - Governance Scorecard mengembalikan angka akurat sesuai domain scope.
3. **Frontend checks:** `npm run lint`, `npx tsc --noEmit`, dan `npm run build` sukses tanpa error.
4. **Worker tests:** pastikan `pytest` tetap hijau (tidak ada regresi dari Fase 1A+).
5. **Rapikan `MEMORY.md` & `README.md`:** perbarui bagian atas `MEMORY.md` (§1 & §13) agar sinkron dengan status Fase 0 + 1A + 1A+ + Fase 2.
