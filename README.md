# LensaData

[![Release](https://img.shields.io/github/v/release/siddiqqulhakim/LensaData?style=flat-square&color=38BDF8&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/releases)
[![License](https://img.shields.io/badge/License-Apache--2.0-34D399?style=flat-square&labelColor=0F172A)](LICENSE)
[![GitHub Stars](https://img.shields.io/github/stars/siddiqqulhakim/LensaData?style=flat-square&color=FBBF24&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/stargazers)
[![CI](https://img.shields.io/github/actions/workflow/status/siddiqqulhakim/LensaData/ci.yml?branch=master&label=CI&style=flat-square&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/actions/workflows/ci.yml)
[![Security](https://img.shields.io/github/actions/workflow/status/siddiqqulhakim/LensaData/security.yml?branch=master&label=Security&style=flat-square&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/actions/workflows/security.yml)

**Bahasa Indonesia** | [English](README.en.md)

**LensaData** adalah platform internal **Metadata Management & Data Governance** untuk membantu tim data dan bisnis menemukan aset data, memahami asal-usul data (*lineage*), menjaga kualitas data, dan mengelola tata kelola data dalam satu tempat.

---

## Apa yang Bisa Dilakukan di LensaData?

| Fitur | Ringkasan |
|---|---|
| **Data Catalog & Hybrid Search (Explore)** | Cari tabel, view, semantic view, dataset/report/dashboard, dan kolom dengan **Hybrid Search (BM25 + Vector RRF)** maupun exact lexical search, *disjunctive facets*, filter domain/tag/status, serta edit metadata langsung (*inline edit*). |
| **Local Vector AI (Zero External API)** | Mesin embedding 100% lokal berbasis CPU (`fastembed` / ONNX, `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2` ID+EN) di ParadeDB `pgvector` tanpa GPU/API AI eksternal: **Hybrid Search**, **Semantic Column Search**, **Similar Assets**, **Duplicate & Redundancy Radar** (`/governance/duplicates`), serta **Auto-Suggest Glossary & Tags**. |
| **Data Lineage & Impact** | Telusuri alur data dari hulu ke hilir (tingkat tabel & kolom) secara interaktif dari dbt, Snowflake, dan Power BI, lengkap dengan analisis dampak perubahan. |
| **Data Quality** | Pantau hasil test kualitas data dan skor kualitas terkini (*DQ Current Score*) per aset maupun per dimensi kualitas. |
| **Governance & Approvals** | Kelola Business Glossary (dengan *Glossary Groups* dan manajemen term langsung), Unified Tags, klasifikasi sensitivitas/PII (propagasi otomatis lewat lineage), kepemilikan domain, dan alur persetujuan 2 tahap (*Data Steward → Data Owner*). |
| **PII Masking Gap Detection & Alerting** | Deteksi otomatis kolom PII (`severity >= 2`, termasuk hasil propagasi lineage) yang belum dilindungi Snowflake Masking Policy, lengkap dengan dashboard `/compliance/pii-gaps` (acknowledge/waive + auto-reopen), auto-resolve saat policy aktif, dan notifikasi webhook (`ALERT_WEBHOOK_URL`). |
| **Comprehensive Audit Log** | Jejak audit *append-only* dengan *before/after diff*, redaksi secret otomatis, IP/request ID, explorer & ekspor CSV/JSON di **Settings → Audit Logs**, serta tab **History** per aset. |
| **Ingestion (dbt, Snowflake & Power BI)** | Hubungkan Snowflake dan Microsoft Power BI dengan kredensial terenkripsi di UI (atau kredensial env server), unggah artefak dbt (`manifest.json`, `catalog.json`, `run_results.json`), jadwalkan sinkronisasi berulang (*Ingestion Scheduler* dengan cron + timezone), dengan log & progress langsung. |
| **Security & Sample Data** | Lihat kebijakan keamanan (*masking/row access policies*, *grants*) serta pratinjau sampel data dan sampel kueri dengan redaksi kolom sensitif/PII otomatis. |
| **Documentation Tab** | Lampirkan dokumentasi per aset katalog maupun Data Product Marketplace: Markdown, PDF, dan diagram ERD Hackolade interaktif. |
| **Internal Marketplace** | Jelajahi katalog *Data Products* (read-only) dari Snowflake Internal Marketplace lengkap dengan dokumentasi, kamus data, sampel kueri, metrik kualitas, dan lineage. |
| **Granular RBAC & OIDC/SSO** | Autentikasi *default-deny* dengan 50 kode izin granular (`resource:action`, termasuk dokumentasi & administrasi), Role Editor untuk membuat/mengubah role kustom, *Default Role* otomatis untuk user SSO baru, dan login OIDC/SSO (PKCE + JWKS: Keycloak, Entra ID, Google). |

---

## Perbandingan: LensaData vs DataHub vs OpenMetadata

Ketiga platform ini sama-sama merupakan proyek *open-source* untuk Metadata Management & Data Governance, namun dirancang dengan *trade-off* arsitektur dan fokus yang berbeda:

| Aspek | **LensaData** | **DataHub** | **OpenMetadata** |
|---|---|---|---|
| **Infrastruktur** | **Single-DB** (PostgreSQL 17 / ParadeDB untuk storage, BM25 search, vector, dan job queue) | Multi-komponen: **Kafka + Elasticsearch/OpenSearch + MySQL/Postgres + GMS** | Multi-komponen: **MySQL/Postgres + Elasticsearch/OpenSearch + orchestrator** |
| **Kebutuhan Resource** | **Sangat ringan (~2–4 GB RAM untuk BM25, atau 4–8 GB RAM dengan Local Vector AI)** — nyaman di 1 VM kecil | **Tinggi (~8–16+ GB RAM, 4+ vCPU)** — butuh cluster multi-node untuk produksi | **Menengah–tinggi (~6–8+ GB RAM, 4 vCPU)** — JVM server + ES/OpenSearch + DB |
| **Kecepatan (Startup & Runtime)** | **Startup < 1 menit**; API Go + UI ringan (entry ~45 kB) + BM25 lokal tanpa hop ES; Snowflake `ACCESS_HISTORY` pakai SQL pushdown & checkpoint resume | Cold start lambat (Kafka + ES + JVM); unggul pada *real-time streaming* di skala besar setelah cluster siap | Startup menengah (JVM + ES + orchestrator); pencarian & UI responsif pada resource memadai |
| **Estimasi Biaya (Self-Hosted)** | **Sangat hemat (~$15–$50/bln)** — 1 VM + 1 Postgres, minim overhead DevOps | **Tinggi (~$300–$1.000+/bln)** — managed Kafka + OpenSearch + RDS + compute (atau DataHub Cloud) | **Menengah–tinggi (~$150–$500+/bln)** — OpenSearch + RDS + compute + orchestrator (atau Collate Cloud) |
| **Tech Stack** | Go 1.26 (`chi`, `River`), Python (`sqlglot`, `fastembed`), React 19 + TS | Java (Spring/GMS), Python ingestion, React | Java (Dropwizard), Python ingestion, React |
| **Cakupan Konektor** | **Fokus mendalam pada dbt, Snowflake & Power BI** (konektor lain menyusul) | **Sangat luas (70+ konektor)** lintas warehouse, BI, streaming, ML | **Sangat luas (80+ konektor)** lintas warehouse, BI, pipeline, ML |
| **Governance & Approval** | **Approval 2-tahap bawaan** (*Steward → Owner*), *inline edit*, **manual override lock**, propagasi PII + **PII Masking Gap Radar**, **Audit Log append-only + diff**, Glossary Groups, Documentation Tab, **Local Vector Search & Duplicate Radar (zero external AI)** | Sangat kuat di metadata graph & event streaming; workflow approval lanjutan sering butuh kustomisasi / edisi Cloud | Kuat di kolaborasi (tasks/threads, glossary, DQ profiler bawaan) |
| **Integrasi Snowflake & BI Lanjutan** | Native: **Semantic Views**, *masking/row access policies*, *grants*, redaksi *sample data* berlapis, `ACCESS_HISTORY` SQL pushdown, `GET_LINEAGE`, `ACCOUNT_USAGE` supplement, Internal Marketplace, serta **Microsoft Power BI** (Scanner/Workspace API, DAX/M lineage) | Dukungan Snowflake luas (beberapa fitur tata kelola lanjutan di edisi komersial) | Dukungan Snowflake & DQ luas dengan skema JSON-first |
| **RBAC & Keamanan** | *Default-deny* per domain + **50 kode izin granular** & Role Editor, kredensial terenkripsi AES-256-GCM; **OIDC/SSO bawaan** (PKCE + JWKS) | OIDC/SAML & RBAC enterprise sangat matang | OIDC/SAML & RBAC berbasis policy sangat matang |
| **Komunitas & Kematangan** | Baru & ringan — mudah dibaca, dikustomisasi, dan di-maintain | Sangat matang, ekosistem & adopsi enterprise besar | Sangat matang, komunitas aktif & UI sangat lengkap |

### Kapan Memilih Masing-Masing?
- **Pilih LensaData** jika Anda menginginkan platform *open-source* yang **ringan tanpa Kafka/Elasticsearch**, cepat dijalankan di Docker Compose, mudah dikustomisasi (Go + React + Python + 1 Postgres), punya dukungan **Snowflake + dbt + Power BI** mendalam, serta butuh **approval 2-tahap & proteksi edit manual** sejak hari pertama.
- **Pilih DataHub** jika Anda beroperasi pada skala besar dengan arsitektur *real-time event streaming* (Kafka) dan membutuhkan puluhan konektor lintas ekosistem data & ML.
- **Pilih OpenMetadata** jika Anda membutuhkan jumlah konektor terbanyak dengan fitur kolaborasi *all-in-one* yang matang dan siap mengelola Elasticsearch/OpenSearch beserta orchestrator-nya.

---

## Mulai Cepat (Quick Start)

### Prasyarat
- **Docker Desktop / Docker Engine** + **Docker Compose v2**
- Tidak perlu menginstal Go, Node.js, atau Python di komputer Anda untuk menjalankan aplikasi.

### 1. Siapkan konfigurasi lingkungan
```bash
cp .env.example .env
```

### 2. Jalankan seluruh layanan
```bash
docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
```
*(Pengguna Linux/macOS/WSL juga dapat memakai `make env && make up`.)*

### 3. Buka aplikasi & login
Akses **http://localhost:3000** di browser. Pada mode `development`, halaman login menyediakan akun demo bawaan untuk mencoba setiap peran:

| Email Demo | Peran | Cakupan Akses |
|---|---|---|
| `admin@lensadata.local` | Admin | Akses penuh (manajemen user, role, domain, ingestion, approval) |
| `engineer@lensadata.local` | Data Engineer | Baca/tulis metadata & jalankan ingestion (global) |
| `custodian@lensadata.local` | Data Custodian | Operasional & ingestion metadata (global) |
| `steward@lensadata.local` | Data Steward | Approval tahap 1 & kurasi metadata (domain `mining`) |
| `owner@lensadata.local` | Data Owner | Approval tahap 2 & edit langsung (domain `mining`) |
| `viewer@lensadata.local` | Viewer | Baca katalog & marketplace (global) |
| `norole@lensadata.local` | Tanpa Role | Contoh *default-deny* (hanya profil `/me`, `/docs`, dan logout) |

> **Port layanan lokal:** Frontend `http://localhost:3000` · API `http://127.0.0.1:8080` · PostgreSQL `127.0.0.1:5432`

---

## Arsitektur Singkat

```
Browser
   │
   ▼
Frontend (React + Nginx :3000) ──▶ API (Go :8080)
                                       │
           ┌───────────────────────────┼───────────────────────┐
           ▼                           ▼                       ▼
  PostgreSQL 17 (ParadeDB) ◀── Job Worker (Go)         Ingestion Worker (Python)
  Full-text Search · Vector    River Queue + Scheduler  dbt, Snowflake & Power BI
```

| Layanan | Teknologi | Peran |
|---|---|---|
| `frontend` | React 19, TypeScript, Tailwind CSS v4, Nginx | Antarmuka web & reverse proxy ke API |
| `api` | Go (`chi`), REST API v1 | Autentikasi + OIDC/SSO, RBAC granular, katalog, governance, dokumentasi, marketplace, orkestrasi job |
| `job-worker` | Go (`River`) + `Scheduler` | Menjalankan antrean job asinkron (dbt upload, Snowflake/Power BI sync, `embed_sync` vector, webhook `pii_gap_alert`) dan scheduler jadwal ingestion |
| `ingestion-worker` | Python 3.12 (`sqlglot`, `fastembed`, Snowflake & Power BI clients) | Ekstraksi metadata, lineage, kualitas, keamanan, marketplace, Power BI, serta layanan embedding CPU lokal (`POST /internal/embed`) |
| `postgres` | ParadeDB (PostgreSQL 17) | Penyimpanan utama, pencarian BM25, `pgvector` HNSW, dan antrean job |
| `migrate` | Go (`goose` + `River`) | Migrasi skema (`00001`–`00034`) & data awal idempotent saat startup |

---

## Perintah Umum & Pengujian

### Menggunakan `Makefile` (opsional)
```bash
make up          # Bangun & jalankan semua layanan
make ps          # Cek status container
make logs        # Lihat log seluruh layanan
make down        # Hentikan layanan (data tetap tersimpan)
make reset-db    # Reset database dari awal
make test        # Jalankan semua test (backend, worker, frontend) di Docker
```

### Pengujian Lokal (untuk Developer)
```bash
# Backend Go
cd backend && go vet ./... && go test -count=1 ./internal/auth ./internal/authz ./internal/config ./internal/jobs ./internal/secrets ./internal/httpapi ./internal/schedule

# Worker Python
cd worker && uv sync --extra dev && uv run pytest -q

# Frontend React
cd frontend && npm install && npm run lint && npx tsc --noEmit && npm run build
```

---

## Rekomendasi Spesifikasi Resource (Docker & Kubernetes)

Rekomendasi berikut disusun dari benchmark aktual pada katalog **~84 ribu entitas** (`1.926` aset, `82.268` kolom, `172` tag) dengan Local Vector Embeddings aktif (total RAM puncak seluruh stack **~1,6 GiB**, ukuran DB ParadeDB termasuk index HNSW **~418 MB** ≈ 4 KB/kolom, cache model ONNX **~241 MB**):

### Ukuran Host / Node

| Tier / Skala Katalog | Volume Kolom | Total vCPU | Total RAM | Storage (SSD/NVMe) |
|---|---|---:|---:|---:|
| **Small / Dev / Pilot** | < 50k kolom | **2 vCPU** | **4 GiB** | **20 GiB** |
| **Recommended Production** | 50k – 250k kolom | **4 vCPU** | **8 GiB** | **50 GiB** |
| **Large Enterprise** | 250k – 1M+ kolom | **8 vCPU** | **16 GiB** | **100+ GiB** |

> Jika `VECTOR_SEARCH_ENABLED=false` (BM25 murni), kebutuhan turun ke **2 vCPU / 2–4 GiB RAM**.

### Alokasi per Service (Kubernetes `requests` / `limits`)

| Service | Replicas | CPU (`req` / `lim`) | RAM (`req` / `lim`) | Volume / Catatan |
|---|---:|---:|---:|---|
| `postgres` (ParadeDB pg17) | 1 | `500m` / `2000m` | `1Gi` / `2Gi–4Gi` | PVC **30–50 GiB** SSD + `/dev/shm` `emptyDir` (`medium: Memory`, `sizeLimit: 512Mi`) |
| `ingestion-worker` (Python + FastEmbed) | 1–2 | `500m` / `2000m–4000m` | `1Gi` / `1.5Gi–2Gi` | PVC `/data/models` **2 GiB** + `/data/uploads` **5 GiB**; set `OMP_NUM_THREADS=2` agar tidak memonopoli CPU node |
| `api` (Go) | 2 (HA) | `100m` / `500m` | `128Mi` / `512Mi` | Mount `/data/uploads` (gunakan PVC **RWX** jika multi-pod) |
| `job-worker` (Go River + Scheduler) | 1–2 | `100m` / `500m` | `128Mi` / `256Mi` | Mount `/data/uploads` (RWX untuk dbt upload) |
| `frontend` (Nginx SPA) | 2 (HA) | `50m` / `200m` | `64Mi` / `128Mi` | Stateless; set `NGINX_RESOLVER` ke CoreDNS & `API_UPSTREAM` ke service API |

> Untuk **Docker Compose** pada 1 VM produksi (4 vCPU / 8 GiB RAM), pastikan `postgres` memiliki `shm_size: 512m` (sudah aktif default di [deploy/docker-compose.yaml](deploy/docker-compose.yaml)) dan opsional tambahkan `OMP_NUM_THREADS=2` / `deploy.resources.limits.cpus: "2.0"` pada `ingestion-worker` agar backfill awal tidak memicu lonjakan CPU penuh.

---

## Checklist Sebelum Produksi

- [ ] Ganti seluruh kredensial default di `.env` (`POSTGRES_PASSWORD`, `SESSION_SECRET` minimal 32 karakter acak, `INGESTION_SERVICE_TOKEN`) dan set `SECRETS_ENCRYPTION_KEY` khusus (disarankan, agar rotasi `SESSION_SECRET` tidak membatalkan kredensial konektor tersimpan).
- [ ] Ubah `APP_ENV=production` agar login demo otomatis nonaktif (`404`), `POST /api/v1/admin/nuke` dinonaktifkan secara default (kecuali `ALLOW_ADMIN_NUKE=true`), dan `AUTH_MODE` wajib `oidc` (fail-closed).
- [ ] Aktifkan autentikasi **OIDC/SSO** (`AUTH_MODE=oidc`, isi `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_REDIRECT_URI`), pastikan akun admin SSO sudah diberi role `admin`, atur *Default Role* jika diperlukan, dan hapus/nonaktifkan akun demo. Lihat panduan in-app `/docs/sso-oidc-setup`.
- [ ] Aktifkan `COOKIE_SECURE=true`, set `INGESTION_DEBUG_SQL=0`, set `DBT_AUTO_INGEST=false` (agar fixture demo tidak otomatis ter-ingest), dan jalankan di balik HTTPS/TLS (Nginx meneruskan `X-Forwarded-Proto` dari Ingress/Cloudflare Tunnel; untuk Kubernetes set `NGINX_RESOLVER` ke CoreDNS dan `API_UPSTREAM` sesuai nama service API).
- [ ] Batasi ekspos port `postgres` dan `api` hanya di jaringan internal; simpan rahasia di *secret manager*.
- [ ] Tentukan apakah `SCHEDULER_ENABLED=true` (default) sesuai kebutuhan, isi kredensial Power BI (`POWERBI_*`) hanya jika memakai mode env default, dan opsional isi `ALERT_WEBHOOK_URL` (Slack/Teams/JSON) untuk notifikasi *PII Masking Policy Gaps*.
- [ ] Untuk pencarian vektor lokal, pastikan volume model `lensadata_models` (`/data/models`) persisten agar model `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2` tidak diunduh ulang tiap restart (atau set `VECTOR_SEARCH_ENABLED=false` jika ingin mode BM25 murni); jalankan **Settings → Diagnostics → Run Backfill** setelah migrasi awal.

### Opsional: Go-Live via Cloudflare Tunnel (Tanpa Port Forwarding)

Jika Anda ingin mengekspos LensaData secara aman lewat domain Cloudflare (misalnya dari VM internal atau server lokal tanpa IP publik), gunakan compose override [deploy/docker-compose.tunnel.yaml](deploy/docker-compose.tunnel.yaml):

1. Buat tunnel di **Cloudflare Zero Trust → Networks → Tunnels**, lalu arahkan **Public Hostname** ke service `HTTP` dengan URL `frontend:8080`.
2. Isi `CLOUDFLARE_TUNNEL_TOKEN` di `.env` (dan pastikan `COOKIE_SECURE=true` serta `OIDC_REDIRECT_URI=https://<domain-anda>/api/v1/auth/callback`).
3. Jalankan stack beserta container `cloudflared`:
   ```bash
   docker compose -f deploy/docker-compose.yaml -f deploy/docker-compose.tunnel.yaml --env-file .env up -d --build
   ```

> **Tip keamanan:** Aktifkan **Cloudflare Access** di depan domain LensaData untuk membatasi akses hanya ke email/organisasi yang diizinkan. Perhatikan pula batas upload paket Cloudflare Free (100 MB/request).

---

## Dokumentasi & Referensi Teknis

- **Spesifikasi REST API (OpenAPI 3.1):** [api/openapi.yaml](api/openapi.yaml)
- **Kontrak Event Ingestion (JSON Schema):** [api/ingestion-schema.json](api/ingestion-schema.json)
- **Panduan Teknis Mendalam (Arsitektur, Migrasi, Invarian RBAC & Lineage):** [MEMORY.md](MEMORY.md)
- **Riwayat Perubahan (Changelog):** [CHANGELOG.md](CHANGELOG.md)
- **Panduan Kontribusi:** [CONTRIBUTING.md](CONTRIBUTING.md)
- **Kebijakan Keamanan:** [SECURITY.md](SECURITY.md)
- **Panduan in-app (SSO/OIDC, Snowflake, dbt, Governance & Marketplace):** `/docs` · `/docs/sso-oidc-setup` · `/docs/snowflake-ingestion` · `/docs/dbt-integration` · `/docs/governance-marketplace`

---

## Lisensi

Proyek ini dirilis di bawah lisensi **Apache License 2.0** — lihat berkas [LICENSE](LICENSE) untuk detail lengkap.
