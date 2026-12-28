Bangun **Fase 3.6 — Dynamic Domains, Role Assignment, Inherited Owner/Steward, & Menu Ingestion (dbt Artifact Upload)** di repositori `LensaData` (`C:\Users\msid9228\IdeaProjects\LensaData`).

> **Prasyarat wajib:** Baca `MEMORY.md` terlebih dahulu (status: Fase 0 + 1A + 1A+ + 2 + 3 + 3.5 selesai). Patuhi semua konvensi & gotcha yang ada (`sqlc.yaml` di `backend/db/`, `api/openapi.yaml` → `cd frontend && npm run generate:api`, `sqlc.arg(lim)/off`, `:execrows` untuk `ON CONFLICT DO NOTHING`, palet `src/lib/badges.ts`, toast notification, default-deny RBAC, bahasa UI **Inggris konsisten**, dan verifikasi penuh di Docker).
>
> **Batasan lingkup:** Hanya konektor **dbt** (upload `manifest.json`, `catalog.json`, `run_results.json`) di menu Ingestion. JANGAN membangun Snowflake live connector, BI connector, atau OIDC pada fase ini.

## 1. Migrasi Database (`backend/db/migrations/00008_dynamic_domains_and_ingestion_ui.sql`)
Buat migrasi `goose` yang bersih dan *idempotent*:
1. **Perluas tabel `domains`:**
   - `default_owner_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL`
   - `default_steward_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL`
   - `is_active BOOL NOT NULL DEFAULT TRUE`
   - `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
2. **Perluas tabel `ingestion_runs`** (agar bisa melacak status upload dari UI):
   - Tambah `uploaded_by UUID NULL REFERENCES users(id) ON DELETE SET NULL`
   - Tambah `error_message TEXT NULL`
   - Pastikan nilai `status` mendukung: `queued`, `running`, `completed`, `failed`.
   - Tambahkan index `(started_at DESC)` dan `(status)` bila belum ada.

Jalankan `sqlc generate` dari `backend/db` setelah menambah query baru di `backend/db/queries/`.

## 2. Dynamic Domains & Role Assignment (Backend + Admin Panel)
### A. Backend API (semua dilindungi `admin:manage` + catat `audit_logs`)
1. **Domains CRUD:**
   - `GET /api/v1/admin/domains`: daftar semua domain (termasuk `is_active`, `default_owner_user_id/name`, `default_steward_user_id/name`, jumlah aset, dan jumlah role bindings).
   - `POST /api/v1/admin/domains`: body `{slug, name, description?, default_owner_user_id?, default_steward_user_id?}` — validasi slug lowercase (`^[a-z0-9][a-z0-9_-]*$`), duplikat → `409 conflict`.
   - `PATCH /api/v1/admin/domains/{id}`: edit `name`, `description`, `default_owner_user_id`, `default_steward_user_id`, `is_active` (jangan izinkan menonaktifkan domain `default`).
   - `DELETE /api/v1/admin/domains/{id}`: tolak dengan `409 conflict` bila slug = `default` atau masih direferensikan oleh `catalog_assets`, `business_glossary_terms`, `approval_requests`, atau `user_role_bindings`.
   - Audit actions: `domain.created`, `domain.updated`, `domain.deleted`.
2. **Role Assignment (`user_role_bindings`):**
   - `POST /api/v1/admin/users/{id}/bindings`: body `{role_name, domain_id?: uuid | null}` — idempotent atau `409` jika binding sudah ada.
   - `DELETE /api/v1/admin/users/{id}/bindings/{binding_id}`: **anti-lockout guard** — tolak `409 conflict` jika ini adalah binding `admin` global terakhir di sistem!
   - Audit actions: `role_binding.created`, `role_binding.deleted`.
3. **Hapus hardcode domain di worker Python (`worker/src/metadata_worker/dbt_parser.py`):**
   - Hapus `KNOWN_DOMAIN_SLUGS`. Biarkan worker meneruskan nilai slug kandidat lowercase dari `meta.lensadata_domain` / tag, dan backend `resolveDomain` yang mencocokkan langsung ke tabel `domains` (`is_active = TRUE`, fallback ke `default`).

### B. Admin Panel UI (`frontend/src/pages/admin.tsx`)
- Tambahkan **Tab `Domains`**: tabel semua domain (slug, name, default owner, default steward, assets count, status active/inactive), tombol **New Domain**, inline/modal edit, dan tombol deactivate/delete dengan pesan jelas jika masih terpakai.
- Perluas **Tab `Users`**: tombol **Assign Role** (pilih Role + Scope Global atau pilih dari daftar domain dinamis) serta tombol `×` untuk mencabut binding (tampilkan toast sukses/error).

## 3. Logika Inherited Owner & Steward (`Effective Owner / Steward`)
- **Prinsip penyimpanan:** Jangan menyalin `default_owner_user_id` domain ke kolom `catalog_assets.owner_user_id`. Biarkan kolom aset tetap `NULL` jika belum di-override, sehingga saat `default_owner` domain diubah di Admin Panel, semua aset yang tidak di-override otomatis ikut berubah.
- **API response (`GET /catalog/assets` dan `GET /catalog/assets/{id}`):**
  - Tambahkan field efektif + sumbernya:
    - `owner_name` / `owner_user_id` (efektif = `COALESCE(asset.owner_user_id, domain.default_owner_user_id)`) + `owner_source`: `"asset"` | `"domain"` | `"none"`
    - `steward_name` / `steward_user_id` (efektif = `COALESCE(asset.steward_user_id, domain.default_steward_user_id)`) + `steward_source`: `"asset"` | `"domain"` | `"none"`
  - Sertakan juga `explicit_owner_user_id` & `explicit_steward_user_id` pada endpoint detail agar form **inline edit** tetap tahu apakah field sedang di-override atau masih kosong (inherited).
- **UI (`discover.tsx` & `asset-detail.tsx`):**
  - Tampilkan owner/steward efektif beserta label halus: **`(inherited from <domain>)`** jika `source === 'domain'`, atau **`(override)`** jika `source === 'asset'`.
- **Scorecard (`GET /api/v1/governance/scorecard`):** hitung `with_owner_pct` dan `with_steward_pct` menggunakan nilai **efektif** (asset override ATAU default domain), dan dokumentasikan hal ini di `api/openapi.yaml`.

## 4. Menu Ingestion (`/ingestion`) — Upload Artefak dbt
Semua berjalan murni di atas Docker Compose menggunakan **shared named volume `lensadata_uploads`** (tanpa perlu bind mount path Windows manual!).

### A. Orkestrasi Docker (`deploy/docker-compose.yaml`)
- Tambahkan named volume `lensadata_uploads` yang di-mount ke `/data/uploads` pada service `api` dan `ingestion-worker`.
- Jalankan server HTTP internal ringan di `ingestion-worker` (mis. `http.server` / Starlette di port `8090` khusus di network internal Docker, **tidak di-expose ke host**) dengan endpoint:
  - `POST /internal/ingest-dbt`: auth Bearer `INGESTION_SERVICE_TOKEN`, body `{run_id, dir, platform?}` → menjalankan `dbt_parser` (`manifest.json`, optional `catalog.json`, optional `run_results.json`) dan mengirim batch ke `INGESTION_API_URL`.
- Tambahkan env `INGESTION_WORKER_URL=http://ingestion-worker:8090` pada `job-worker`.

### B. Backend API (`api/openapi.yaml` + Go handlers + River job)
- `POST /api/v1/ingestion/dbt/upload` (auth session, wajib permission **`ingestion:run`**):
  - Menerima `multipart/form-data`:
    - `manifest` (**wajib**, `.json`, valid JSON object yang punya key `nodes` atau `sources`)
    - `catalog` (opsional, `.json`, valid JSON object)
    - `run_results` (opsional, `.json`, valid JSON object)
    - `platform` (opsional, default auto-detect dari `manifest.metadata.adapter_type`)
  - Batas ukuran total aman (mis. `100 MiB`; validasi & return `413`/`422` bila tidak sesuai).
  - Simpan file ke `/data/uploads/<run_id>/{manifest,catalog,run_results}.json`.
  - Dalam satu transaksi DB: buat baris `ingestion_runs` (`source_type='dbt'`, `status='queued'`, `uploaded_by=user.ID`), catat `audit_logs` (`ingestion.dbt.uploaded`), dan enqueue **River job `dbt_upload_ingest`** (`internal/jobs/`).
  - Return **`202 Accepted`**: `{run_id, job_id, status: "queued"}`.
- **River Worker (`DbtUploadIngestWorker`):**
  - Update `ingestion_runs.status = 'running'`.
  - Panggil `POST {INGESTION_WORKER_URL}/internal/ingest-dbt` dengan `INGESTION_SERVICE_TOKEN`.
  - Bila gagal → set `status = 'failed'` & `error_message` ringkas; bersihkan folder `/data/uploads/<run_id>` di `defer` setelah job selesai (atau simpan hanya saat debug).
- `GET /api/v1/ingestion/runs` (auth session, wajib **`ingestion:run`** atau **`admin:manage`**):
  - Mengembalikan riwayat `ingestion_runs` terbaru (`limit`, `offset`, filter `source_type`/`status`), lengkap dengan `uploaded_by_name`, `assets_upserted`, `edges_upserted`, `started_at`, `finished_at`, `error_message`.

### C. Frontend Menu `Ingestion` (`frontend/src/pages/ingestion.tsx`)
- Tambahkan item sidebar **`Ingestion`** (ikon `UploadCloud` / `Workflow`, hanya tampil bila user punya **`ingestion:run`** atau **`admin:manage`**).
- Bagian atas: **dbt Artifact Upload Card** (dengan badge info *"dbt supported · additional connectors coming soon"*):
  - 3 zona *file picker / drag-and-drop*: **`manifest.json` (Required)**, **`catalog.json` (Optional)**, **`run_results.json` (Optional)**.
  - Tampilkan ukuran file terpilih dan tombol hapus per file.
  - Dropdown **`Platform`** (`Auto-detect from manifest`, `snowflake`, `postgres`, `bigquery`, `duckdb`, `spark`).
  - Tombol **`Start dbt Ingestion`** (disabled bila `manifest.json` belum dipilih).
- Bagian bawah: **Ingestion Run History** table (`Run ID`, `Source`, `Uploaded By`, `Status` badge, `Assets`, `Edges`, `Started`, `Finished`, `Error`). Otomatis *polling* setiap 3 detik selama masih ada run berstatus `queued`/`running`.

## 5. Verifikasi Penuh di Docker (Exit Criteria)
1. Sinkronkan `api/openapi.yaml`, jalankan `sqlc generate`, dan `cd frontend && npm run generate:api`.
2. `docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build`: migrasi `00008` sukses, volume `lensadata_uploads` ter-mount di `api` & `ingestion-worker`, semua container *healthy*.
3. **Backend tests (`internal/integration/`):**
   - CRUD domain: create, duplicate `409`, update default owner/steward, delete domain terpakai → `409`, delete domain kosong → `204`.
   - Role binding: assign, duplicate → `409`, revoke, anti-lockout saat mencoba hapus binding `admin` global terakhir → `409`.
   - Inherited owner/steward: aset tanpa explicit owner mewarisi `default_owner` domain (`owner_source='domain'`); setelah di-set di aset menjadi `owner_source='asset'`; mengubah `default_owner` domain langsung memperbarui nilai efektif aset yang tidak di-override.
   - `POST /api/v1/ingestion/dbt/upload`: `viewer@`/`norole@` → `403`, tanpa `manifest` → `422`, upload valid → `202` + status run & aset masuk DB.
4. **Worker tests (`pytest`):**
   - Parser menerima slug domain baru di luar seed lama (tanpa `KNOWN_DOMAIN_SLUGS` hardcoded).
   - Endpoint internal `/internal/ingest-dbt` menolak token salah (`401`) dan memproses fixture dbt valid.
5. **Frontend checks:** `npm run lint` (0 errors), `npx tsc --noEmit`, dan `npm run build` sukses di Docker.
6. **Perbarui `MEMORY.md` & `README.md`** mencatat Fase 3.6 dan cara upload dbt lewat `/ingestion`.
