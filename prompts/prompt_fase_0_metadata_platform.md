Bangun fondasi proyek (Fase 0) untuk platform internal **Metadata Management & Data Governance** dengan arsitektur **Control Plane + Ingestion Worker + Unified Database**. Fokus HANYA pada fondasi, autentikasi/RBAC, skema dasar, kontrak API, kerangka UI, dan setup Docker penuh—JANGAN membangun fitur katalog/lineage/glossary/marketplace Fase 1–5 terlebih dahulu.

## 1. Prinsip Eksekusi: Semua Berjalan di Atas Docker
- Seluruh layanan (database, migrasi, backend API, River background worker, Python ingestion worker skeleton, dan frontend) **wajib berjalan di dalam Docker Compose** dengan **satu perintah** (`docker compose up -d --build`) dari root repositori.
- Tidak boleh ada syarat instalasi manual Go, Node.js, Python, atau `goose` di mesin host agar aplikasi bisa dijalankan dan diuji.
- Gunakan **healthcheck**, **`depends_on` dengan `condition: service_healthy`**, dan **container init/migrate sekali jalan** (exit 0 setelah selesai) agar urutan startup deterministik dan aman.
- Sediakan pula profil/opsi *dev* atau target `Makefile` (`make up`, `make down`, `make logs`, `make test`, `make migrate`, `make reset-db`) yang seluruhnya memanggil `docker compose`.

## 2. Tech Stack (Wajib)
- **Backend API & Worker (Control Plane):** Go 1.23+, router `chi`, driver `pgx/v5`, query generator *type-safe* `sqlc` (tanpa ORM berat), migrasi database `goose`.
- **Database:** PostgreSQL 17+ menggunakan image **ParadeDB** (sudah menyertakan ekstensi `pg_search` / BM25 dan `pgvector`) — aktifkan ekstensi `pg_search`, `vector`, dan `pg_trgm` di migrasi awal.
- **Job Queue & Scheduler:** **River** (`github.com/riverqueue/river`) di atas PostgreSQL (tanpa Redis, Kafka, atau Airflow).
- **Ingestion Worker (Skeleton):** Python 3.12+ (proyek dikelola dengan `uv` / `pyproject.toml`), berjalan dalam container terpisah, siap menerima trigger/job dan mengirim metadata ke API menggunakan kontrak JSON/OpenAPI netral (mirip konsep OpenLineage).
- **Frontend:** React 18/19 + TypeScript + Vite + Tailwind CSS + shadcn/ui + TanStack Query + React Router + `lucide-react`. Build produksi di-serve lewat container ringan (Nginx atau *multi-stage* static serve) dengan reverse proxy `/api/` menuju service `api` agar bebas masalah CORS.
- **API Contract:** Spesifikasi **OpenAPI 3.1** (`../api/openapi.yaml`) sebagai sumber kebenaran tunggal antara backend Go, worker Python, dan frontend (sertakan skrip/command generate tipe TypeScript via `openapi-typescript`).
- **Auth & RBAC:** OIDC / SSO (standard OAuth2 Authorization Code + PKCE, configurable via `.env` untuk Entra ID/Okta/Keycloak) + **dev-mode local login** khusus `APP_ENV=development` agar bisa langsung diuji secara lokal. Gunakan session cookie `HttpOnly`, `SameSite=Lax`, `Secure` (saat HTTPS) yang ditandatangani dengan `SESSION_SECRET`.

## 3. Struktur Direktori (Monorepo)
```text
.
├── api/
│   ├── openapi.yaml              # Kontrak REST API v1 & ingestion contract
│   └── ingestion-schema.json     # JSON Schema netral untuk payload metadata scan
├── backend/
│   ├── cmd/
│   │   ├── api/main.go           # Entry point HTTP API server
│   │   ├── worker/main.go        # Entry point River background job runner
│   │   └── migrate/main.go       # Runner migrasi goose + River + optional seed
│   ├── db/
│   │   ├── migrations/           # File SQL bernomor (goose)
│   │   ├── queries/              # Query SQL untuk sqlc
│   │   └── sqlc.yaml
│   ├── internal/
│   │   ├── auth/                 # OIDC handler, session middleware, dev auth
│   │   ├── authz/                # Centralized RBAC engine: Can(user, perm, domainID)
│   │   ├── config/               # Env loader & validator
│   │   ├── db/                   # pgxpool, transaction helper, generated sqlc code
│   │   ├── httpapi/              # Router chi, middleware (logging, recovery, request ID)
│   │   ├── ingestion/            # Endpoint skeleton POST /api/v1/ingestion/events
│   │   └── jobs/                 # Registrasi job River + contoh job `ping`
│   ├── go.mod
│   └── Dockerfile                # Multi-stage build (api, worker, migrate)
├── frontend/
│   ├── src/
│   │   ├── api/                  # Typed API client hasil generate OpenAPI
│   │   ├── components/           # Layout shell (sidebar, header, role guard)
│   │   ├── pages/                # Login, Home/Dashboard, Admin placeholder, 403/404
│   │   └── hooks/                # Auth context & usePermission()
│   ├── Dockerfile                # Multi-stage build -> Nginx static + proxy /api
│   ├── nginx.conf
│   ├── package.json
│   └── vite.config.ts
├── worker/
│   ├── pyproject.toml
│   ├── Dockerfile                # Container Python ringan untuk ingestion worker
│   └── src/metadata_worker/
│       ├── main.py               # Entry point CLI/worker skeleton
│       └── client.py             # Typed HTTP client menuju API Control Plane
├── deploy/
│   └── docker-compose.yaml       # Orkestrasi penuh: postgres, migrate, api, job-worker, ingestion-worker, frontend
├── .github/workflows/ci.yml      # Lint, type-check, test, dan Docker build check
├── .env.example
├── Makefile
└── README.md
```

## 4. Konfigurasi Docker Compose (`../deploy/docker-compose.yaml`)
Pastikan seluruh service berikut terhubung dalam satu Docker network internal:
1. `postgres`: Image ParadeDB (Postgres 17+), named volume persisten, port di-bind ke `127.0.0.1:5432:5432`, healthcheck `pg_isready`.
2. `migrate`: Menggunakan image backend Go (`cmd/migrate`), menunggu `postgres` *healthy*, menjalankan migrasi `goose` + migrasi tabel internal River + seed role/permission/dev-user (idempotent), lalu berhenti dengan exit code `0`.
3. `api`: Server HTTP Go (`cmd/api`), menunggu `migrate` sukses (`service_completed_successfully`), healthcheck `/readyz`.
4. `job-worker`: Background runner **River** (`cmd/worker`), menunggu `migrate` sukses, memproses antrean job (termasuk job `ping`).
5. `ingestion-worker`: Container Python skeleton (`metadata_worker`), menunggu `api` *healthy*, menjalankan *health/contract self-check* dan siap menerima tugas pada Fase 1 (gunakan mode daemon idle/loop ringan atau profile agar tidak terus restart).
6. `frontend`: Build produksi React/TS/Vite di belakang Nginx, expose `http://localhost:${APP_PORT:-3000}`, reverse proxy `/api/` dan `/healthz` ke `http://api:8080`.

Sertakan `../.dockerignore` yang bersih di setiap konteks build agar build cepat dan tidak menyalin `node_modules`, `.git`, atau `.env`.

## 5. Skema Database Awal (Migrasi `goose`)
Buat migrasi bernomor yang bersih dan *idempotent* untuk fondasi Fase 0:
1. `00001_extensions.sql`: Aktifkan `pg_search`, `vector`, dan `pg_trgm`.
2. `00002_auth_rbac.sql`:
   - `users` (`id UUID PK`, `email UNIQUE`, `display_name`, `oidc_subject`, `is_active`, `created_at`, `updated_at`)
   - `domains` (`id UUID PK`, `slug UNIQUE`, `name`, `description`, `created_at`)
   - `roles` (`id UUID PK`, `name UNIQUE`, `description`) — seed: `viewer`, `data_engineer`, `data_steward`, `data_owner`, `admin`
   - `permissions` (`id UUID PK`, `code UNIQUE`, `description`) — seed minimal: `metadata:read`, `metadata:write`, `glossary:approve`, `ingestion:run`, `admin:manage`
   - `role_permissions` (`role_id`, `permission_id`, PK komposit)
   - `user_role_bindings` (`id UUID PK`, `user_id`, `role_id`, `domain_id NULL` untuk global atau scoped per domain, `created_at`)
   - `audit_logs` (`id UUID PK`, `actor_user_id`, `action`, `resource_type`, `resource_id`, `metadata JSONB`, `created_at`)
3. Migrasi **River**: dijalankan lewat `rivermigrate` pada `cmd/migrate/main.go` sehingga skema selalu sinkron dengan versi River yang terpasang.

## 6. Kontrak API & Keamanan Inti
- Semua endpoint selain `/healthz`, `/readyz`, dan `/api/v1/auth/*` wajib melewati middleware autentikasi.
- Endpoint awal yang harus berfungsi end-to-end:
  - `GET /healthz` & `GET /readyz` (cek koneksi Postgres)
  - `GET /api/v1/auth/login`, `GET /api/v1/auth/callback`, `POST /api/v1/auth/logout`, `GET /api/v1/me` (profil user + role & permission efektif)
  - `GET /api/v1/admin/overview` (dilindungi `admin:manage`)
  - `POST /api/v1/jobs/ping` (dilindungi `ingestion:run`, memasukkan job dummy ke **River** secara transaksional & mengembalikan `job_id`)
  - `POST /api/v1/ingestion/events` (skeleton endpoint terautentikasi service token `INGESTION_SERVICE_TOKEN` untuk menerima payload sesuai `../api/ingestion-schema.json`, validasi skema & catat ke `audit_logs`)
- **RBAC terpusat:** Implementasikan satu fungsi `authz.Can(user, permission, domainID)` di backend dan hook `usePermission(permission, domainId)` di frontend. Setiap aksi sensitif wajib dicek di server, dan halaman tanpa izin menampilkan `403 Forbidden`.
- **Structured logging:** Gunakan `log/slog` (JSON) di Go dengan `request_id` di setiap log.
- **Tanpa secret hardcode:** Semua kredensial wajib lewat environment variable di `.env` (dengan `.env.example` lengkap); jangan pernah commit nilai secret asli di `docker-compose.yaml`.

## 7. Kebutuhan Frontend (Shell Fase 0)
- Tampilan modern, bersih, profesional, dan ringan: sidebar navigasi responsif, topbar dengan pencarian placeholder, profil user, serta badge role aktif.
- Navigasi *placeholder* untuk fase berikutnya: `Discover`, `Glossary`, `Lineage`, `Quality`, `Marketplace`, dan `Admin` (menu `Admin` hanya tampil bila user punya `admin:manage`).
- Sediakan tombol uji di halaman utama/Admin untuk memicu `POST /api/v1/jobs/ping` guna membuktikan alur **Browser → Frontend (Nginx) → Go API → River → Postgres → Go Job Worker** berjalan end-to-end di atas Docker.
- Gunakan *generated TypeScript types* dari `../api/openapi.yaml`.

## 8. Automated Tests & Verification (Exit Criteria)
Pastikan seluruh langkah berikut berhasil dijalankan **di dalam Docker**:
1. `cp .env.example .env && docker compose -f deploy/docker-compose.yaml up -d --build` berjalan bersih: `postgres` *healthy*, `migrate` exit `0` dengan ekstensi `pg_search` & `vector` aktif, `api` *healthy*, `job-worker` aktif, `ingestion-worker` siap, dan `frontend` dapat diakses di `http://localhost:3000`.
2. Automated test backend (jalankan via `docker compose` / `Makefile`):
   - `authz.Can()` (global role, domain-scoped role, denied).
   - Middleware autentikasi (`401` tanpa sesi, `403` kurang permission).
   - Enqueue job ke River dan eksekusi handler `ping` hingga status *completed*.
   - Validasi payload & service token pada `POST /api/v1/ingestion/events`.
3. Frontend check: `npm run lint`, `npx tsc --noEmit`, dan `npm run build` sukses (baik saat Docker build maupun lewat target test).
4. Python worker check: unit test memvalidasi payload terhadap `../api/ingestion-schema.json`.
5. `../README.md` berisi panduan lengkap menjalankan semuanya di Docker (`up`, `seed`, login dev, uji job `ping`, `logs`, `test`, `down`, `reset-db`), serta checklist keamanan sebelum produksi (mengaktifkan OIDC asli, mengganti semua secret/password default, mematikan dev auth).
