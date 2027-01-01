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
| **Data Catalog & Search** | Cari tabel, view, semantic view, dan kolom dengan pencarian cepat, filter domain/tag/status, serta edit metadata langsung (*inline edit*). |
| **Data Lineage & Impact** | Telusuri alur data dari hulu ke hilir (tingkat tabel & kolom) secara interaktif dari dbt dan Snowflake, lengkap dengan analisis dampak perubahan. |
| **Data Quality** | Pantau hasil test kualitas data dan skor kualitas terkini (*DQ Current Score*) per aset maupun per dimensi kualitas. |
| **Governance & Approvals** | Kelola Business Glossary, Unified Tags, klasifikasi sensitivitas/PII (propagasi otomatis lewat lineage), kepemilikan domain, dan alur persetujuan 2 tahap (*Data Steward → Data Owner*). |
| **Ingestion (dbt & Snowflake)** | Hubungkan Snowflake dengan kredensial terenkripsi di UI atau unggah artefak dbt (`manifest.json`, `catalog.json`, `run_results.json`) untuk sinkronisasi otomatis dengan log & progress langsung. |
| **Security & Sample Data** | Lihat kebijakan keamanan (*masking/row access policies*, *grants*) serta pratinjau sampel data dan sampel kueri dengan redaksi kolom sensitif/PII otomatis. |
| **Internal Marketplace** | Jelajahi katalog *Data Products* (read-only) dari Snowflake Internal Marketplace lengkap dengan dokumentasi, kamus data, sampel kueri, metrik kualitas, dan lineage. |

---

## Perbandingan: LensaData vs DataHub vs OpenMetadata

Ketiga platform ini sama-sama merupakan proyek *open-source* untuk Metadata Management & Data Governance, namun dirancang dengan *trade-off* arsitektur dan fokus yang berbeda:

| Aspek | **LensaData** | **DataHub** | **OpenMetadata** |
|---|---|---|---|
| **Infrastruktur** | **Single-DB** (PostgreSQL 17 / ParadeDB untuk storage, BM25 search, vector, dan job queue) | Multi-komponen: **Kafka + Elasticsearch/OpenSearch + MySQL/Postgres + GMS** | Multi-komponen: **MySQL/Postgres + Elasticsearch/OpenSearch + orchestrator** |
| **Kebutuhan Resource** | **Sangat ringan (~1–2 GB RAM, 1–2 vCPU)** — nyaman di 1 VM kecil / laptop dev | **Tinggi (~8–16+ GB RAM, 4+ vCPU)** — butuh cluster multi-node untuk produksi | **Menengah–tinggi (~6–8+ GB RAM, 4 vCPU)** — JVM server + ES/OpenSearch + DB |
| **Kecepatan (Startup & Runtime)** | **Startup < 1 menit**; API Go + UI ringan (entry ~45 kB) + BM25 lokal tanpa hop ES; Snowflake `ACCESS_HISTORY` pakai SQL pushdown & checkpoint resume | Cold start lambat (Kafka + ES + JVM); unggul pada *real-time streaming* di skala besar setelah cluster siap | Startup menengah (JVM + ES + orchestrator); pencarian & UI responsif pada resource memadai |
| **Estimasi Biaya (Self-Hosted)** | **Sangat hemat (~$15–$50/bln)** — 1 VM + 1 Postgres, minim overhead DevOps | **Tinggi (~$300–$1.000+/bln)** — managed Kafka + OpenSearch + RDS + compute (atau DataHub Cloud) | **Menengah–tinggi (~$150–$500+/bln)** — OpenSearch + RDS + compute + orchestrator (atau Collate Cloud) |
| **Tech Stack** | Go (`chi`, `River`), Python (`sqlglot`), React 19 + TS | Java (Spring/GMS), Python ingestion, React | Java (Dropwizard), Python ingestion, React |
| **Cakupan Konektor** | **Fokus mendalam pada dbt & Snowflake** (konektor lain menyusul) | **Sangat luas (70+ konektor)** lintas warehouse, BI, streaming, ML | **Sangat luas (80+ konektor)** lintas warehouse, BI, pipeline, ML |
| **Governance & Approval** | **Approval 2-tahap bawaan** (*Steward → Owner*), *inline edit*, **manual override lock** (anti tertimpa re-ingest), propagasi PII otomatis | Sangat kuat di metadata graph & event streaming; workflow approval lanjutan sering butuh kustomisasi / edisi Cloud | Kuat di kolaborasi (tasks/threads, glossary, DQ profiler bawaan) |
| **Integrasi Snowflake Lanjutan** | Native: **Semantic Views**, *masking/row access policies*, *grants*, redaksi *sample data* berlapis, `ACCESS_HISTORY` SQL pushdown, `GET_LINEAGE`, & Internal Marketplace | Dukungan Snowflake luas (beberapa fitur tata kelola lanjutan di edisi komersial) | Dukungan Snowflake & DQ luas dengan skema JSON-first |
| **RBAC & Keamanan** | *Default-deny* per domain, kredensial terenkripsi AES-256-GCM; **OIDC/SSO sedang dalam roadmap** | OIDC/SAML & RBAC enterprise sangat matang | OIDC/SAML & RBAC berbasis policy sangat matang |
| **Komunitas & Kematangan** | Baru & ringan — mudah dibaca, dikustomisasi, dan di-maintain | Sangat matang, ekosistem & adopsi enterprise besar | Sangat matang, komunitas aktif & UI sangat lengkap |

### Kapan Memilih Masing-Masing?
- **Pilih LensaData** jika Anda menginginkan platform *open-source* yang **ringan tanpa Kafka/Elasticsearch**, cepat dijalankan di Docker Compose, mudah dikustomisasi (Go + React + Python + 1 Postgres), punya dukungan **Snowflake + dbt** mendalam, serta butuh **approval 2-tahap & proteksi edit manual** sejak hari pertama.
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
| `admin@lensadata.local` | Admin | Akses penuh (manajemen user, domain, ingestion, approval) |
| `engineer@lensadata.local` | Data Engineer | Baca/tulis metadata & jalankan ingestion (global) |
| `steward@lensadata.local` | Data Steward | Approval tahap 1 & kurasi metadata (domain `mining`) |
| `owner@lensadata.local` | Data Owner | Approval tahap 2 & edit langsung (domain `mining`) |
| `viewer@lensadata.local` | Viewer | Baca katalog & marketplace (global) |
| `norole@lensadata.local` | Tanpa Role | Contoh *default-deny* (hanya akses dasar & marketplace publik) |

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
  Full-text Search · Vector    Background Queue        dbt & Snowflake Extractor
```

| Layanan | Teknologi | Peran |
|---|---|---|
| `frontend` | React 19, TypeScript, Tailwind CSS v4, Nginx | Antarmuka web & reverse proxy ke API |
| `api` | Go (`chi`), REST API v1 | Autentikasi, RBAC, katalog, governance, marketplace, orkestrasi job |
| `job-worker` | Go (`River`) | Menjalankan antrean job asinkron (dbt upload & Snowflake sync) |
| `ingestion-worker` | Python 3.12 (`sqlglot`, Snowflake connector) | Ekstraksi metadata, lineage, kualitas, keamanan, dan marketplace |
| `postgres` | ParadeDB (PostgreSQL 17) | Penyimpanan utama, pencarian BM25, dan antrean job |
| `migrate` | Go (`goose` + `River`) | Migrasi skema & data awal idempotent saat startup |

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
cd backend && go vet ./... && go test -count=1 ./internal/auth ./internal/authz ./internal/config ./internal/jobs ./internal/secrets

# Worker Python
cd worker && uv sync --extra dev && uv run pytest -q

# Frontend React
cd frontend && npm install && npm run lint && npx tsc --noEmit && npm run build
```

---

## Checklist Sebelum Produksi

- [ ] Ganti seluruh kredensial default di `.env` (`POSTGRES_PASSWORD`, `SESSION_SECRET` minimal 32 karakter acak, `INGESTION_SERVICE_TOKEN`).
- [ ] Ubah `APP_ENV=production` agar login demo otomatis nonaktif (`404`).
- [ ] Aktifkan autentikasi **OIDC/SSO** (`AUTH_MODE=oidc`) sebelum digunakan secara luas, pastikan akun admin SSO sudah diberi role `admin`, atur *Default Role* jika diperlukan, dan hapus/nonaktifkan akun demo.
- [ ] Aktifkan `COOKIE_SECURE=true`, set `INGESTION_DEBUG_SQL=0`, set `DBT_AUTO_INGEST=false` (agar fixture demo tidak otomatis ter-ingest), dan jalankan di balik HTTPS/TLS.
- [ ] Batasi ekspos port `postgres` dan `api` hanya di jaringan internal; simpan rahasia di *secret manager*.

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

---

## Lisensi

Proyek ini dirilis di bawah lisensi **Apache License 2.0** — lihat berkas [LICENSE](LICENSE) untuk detail lengkap.
