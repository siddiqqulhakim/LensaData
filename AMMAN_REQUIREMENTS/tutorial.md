# Tutorial Menjalankan AI Coding Agent Secara Otonom (M0 → M5)

Dokumen ini adalah panduan lengkap agar kamu bisa **menyiapkan lingkungan sekali**, lalu **menyuruh AI coding agent menjalankan seluruh Milestone M0 → M5 sampai selesai** (misalnya ditinggal tidur) dengan aman dan rapi.

---

## 1. Daftar File di Folder `AMMAN_REQUIREMENTS/`

| Urutan | File | Fungsi |
|---|---|---|
| Acuan | `requirements.md` | Spesifikasi kebutuhan #1–#10, status aktual, dan keputusan terkunci. |
| **M0** | `prompt_m0_semantic_views_and_security.md` | Migrasi `00021` — `SEMANTIC VIEW`, Security Info, Policy Applied, `SECURE VIEW`. |
| **M1** | `prompt_m1_sample_data_and_queries.md` | Migrasi `00022` — Sample Data (opt-in + redaction PII) & Sample Queries (agregasi SQL-side). |
| **M2** | `prompt_m2_dq_current_score_and_lineage.md` | Migrasi `00023` — Tabel `DQ_CURRENT_SCORE` (dari dbt ingestion) & Lineage Provenance Polish (`edge_sources[]`). |
| **M3** | `prompt_m3_data_product_marketplace.md` | Migrasi `00024` — Snowflake Internal Marketplace (ingest Listings/Shares Snowflake saja). |
| **M4** | `prompt_m4_snowflake_sso_oidc.md` | Migrasi `00025` — Interface SSO/OIDC (PKCE/JWKS) + mock OIDC server tests + runbook. |
| **M5** | `prompt_m5_rbac_segregation.md` | Migrasi `00026` — Segregasi RBAC 5 persona (`viewer` → Business User, `data_engineer` → Developer). |
| Panduan | `tutorial.md` | Dokumen ini. |

---

## 2. Persiapan Sebelum Menjalankan AI (5–10 Menit)

### A. Commit Baseline & Amankan Git Branch (Wajib!)
Jangan pernah biarkan agent otonom bekerja langsung di `main` atau di atas perubahan uncommitted. Saat ini perubahan Fase 4D–4F (`00018`–`00020`) masih ada di working tree — commit dulu baseline-nya, lalu buat branch baru:
```powershell
git status
# Jika masih ada perubahan Fase 4D-4F yang belum di-commit:
git add -A
git commit -m "chore: checkpoint baseline fase 4d-4f (migrations 00018-00020) and amman requirements"
git checkout -b feat/amman-requirements-m0-m5
```

### B. Pastikan Docker Stack Sehat
```powershell
docker compose -f deploy/docker-compose.yaml --env-file .env ps
```
Kalau belum jalan:
```powershell
docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
```

### C. Cara Memberikan Kredensial Snowflake dengan Aman (**Jangan Paste di Chat!**)
> **Penting:** jangan pernah menempel password atau isi file `.p8` langsung ke chat AI atau ke file markdown/Git.

1. Buka UI LensaData: `http://localhost:3000/settings/ingestion`.
2. Klik **Add Service** / **Edit** pada service Snowflake (`amman_snowflake`).
3. Isi **Password** atau upload file **Private Key `.p8`/`.pem`** + optional passphrase di drawer UI.
   - LensaData otomatis menyimpannya terenkripsi **AES-256-GCM** di kolom `services.secrets_enc`.
4. Klik **Test Connection** untuk memastikan kredensial valid.
5. AI agent nanti tinggal memanggil endpoint internal API (`POST /api/v1/services/{id}/test` atau `/run`) — agent tidak perlu tahu isi passwordmu!

### D. Cara Memberikan File JSON dbt (`manifest.json`, `catalog.json`, `run_results.json`)
Pilih salah satu cara:
- **Cara 1 (Paling mudah — lewat UI):** buka `http://localhost:3000/settings/ingestion` → klik **Upload Artifacts** pada service dbt (`dbt_amman_platform`) → pilih `manifest.json` (wajib), `catalog.json` & `run_results.json` (opsional) → klik upload.
- **Cara 2 (Otomatis untuk AI lewat `.env`):** taruh folder `target/` dbt di host (di luar atau di folder yang di-ignore Git), lalu set di `.env`:
  ```env
  DBT_ARTIFACTS_HOST_DIR=C:/path/ke/dbt/target
  DBT_AUTO_INGEST=true
  ```
  Setelah itu cukup sampaikan **path foldernya** ke AI (bukan paste isi JSON-nya).

---

## 3. Master Prompt (Copy-Paste ke AI Coding Agent)

Jika menggunakan Antigravity / Claude Code / Codex, kamu bisa memakai **`/goal`** (sangat disarankan untuk task panjang) lalu paste prompt di bawah ini:

```text
Jalankan implementasi lengkap LensaData Milestone M0 sampai M5 secara berurutan dan otonom
berdasarkan file-file di folder AMMAN_REQUIREMENTS/:

1. Baca dulu:
   - MEMORY.md
   - README.md
   - AMMAN_REQUIREMENTS/requirements.md

2. Eksekusi berurutan SATU PER SATU hingga tuntas (jangan lompat milestone sebelum gate lulus):
   - AMMAN_REQUIREMENTS/prompt_m0_semantic_views_and_security.md
   - AMMAN_REQUIREMENTS/prompt_m1_sample_data_and_queries.md
   - AMMAN_REQUIREMENTS/prompt_m2_dq_current_score_and_lineage.md
   - AMMAN_REQUIREMENTS/prompt_m3_data_product_marketplace.md
   - AMMAN_REQUIREMENTS/prompt_m4_snowflake_sso_oidc.md
   - AMMAN_REQUIREMENTS/prompt_m5_rbac_segregation.md

3. Semua keputusan desain sudah terkunci di dalam masing-masing prompt dan §10 requirements.md.
   Jangan berhenti untuk bertanya hal-hal yang sudah diputuskan (skip grill-me).

4. ATURAN KEAMANAN KERAS (WAJIB):
   - Bekerja hanya di branch git aktif (bukan main). Jangan jalankan git push --force.
   - DILARANG memanggil endpoint/tombol Nuke Assets pada database dev.
   - DILARANG menjalankan DDL/mutasi destruktif ke akun Snowflake live. Hanya operasi read-only
     via service yang sudah dikonfigurasi (jika ada), dan graceful warning bila privilege kurang.
   - DILARANG mencetak password, private key, token, atau isi baris sample data ke log/laporan.
   - Jangan menghapus atau melemahkan test yang gagal untuk memaksa build hijau; perbaiki akar masalahnya.

5. KONVENSI TEKNIS WAJIB DI SETIAP MILESTONE:
   - Migrasi berurutan & idempotent (baseline saat ini berhenti di 00020_lineage_history_watermarks.sql):
     00021 (M0), 00022 (M1), 00023 (M2), 00024 (M3), 00025 (M4), 00026 (M5).
   - JANGAN hapus atau timpa fitur Fase 4D/4E/4F: stateful checkpoint (snowflake_checkpoint.py),
     SNOWFLAKE.CORE.GET_LINEAGE, ACCESS_HISTORY native lineage + watermarks, dan enum edge_source
     existing ("snowflake_get_lineage", "snowflake_access_history") di ingestion-schema.json!
   - Setiap perubahan backend/db/queries/*.sql -> jalankan `sqlc generate` dari folder backend/db.
   - Setiap perubahan api/ingestion-schema.json -> salin identik ke backend/internal/httpapi/schema/ingestion-schema.json.
   - Setiap perubahan api/openapi.yaml -> jalankan `npm run generate:api` di folder frontend/.
   - Setiap tabel baru wajib ditambahkan ke NukeAssetsTx di backend/internal/httpapi/nuke.go + nuke_test.go.
   - Jangan gunakan tag <select> native di frontend (pakai SelectMenu di components/ui/pickers.tsx).
   - Setelah recreate container `api`, jalankan `docker compose -f deploy/docker-compose.yaml restart frontend`.
   - Windows host tidak punya `make`; gunakan perintah docker compose / docker build / docker run langsung.

6. VERIFICATION GATE WAJIB DI AKHIR SETIAP MILESTONE:
   a. Apply migrasi terbaru ke postgres Docker (`migrate` service / rebuild stack).
   b. Worker tests:
      docker build -f worker/Dockerfile --target test -t lensadata-worker-test .
      docker run --rm lensadata-worker-test
   c. Backend tests (terhadap network lensadata_default):
      docker build -f backend/Dockerfile --target test -t lensadata-backend-test ./backend
      docker run --rm --network lensadata_default `
        -e DATABASE_URL="postgres://lensadata:<POSTGRES_PASSWORD_DARI_ENV>@postgres:5432/lensadata?sslmode=disable" `
        -e SESSION_SECRET="<SESSION_SECRET_DARI_ENV>" `
        -e INGESTION_SERVICE_TOKEN="<INGESTION_SERVICE_TOKEN_DARI_ENV>" `
        lensadata-backend-test sh -c "go vet ./... && go test -count=1 ./..."
   d. Frontend checks:
      docker build -f frontend/Dockerfile --target builder -t lensadata-frontend-test ./frontend
      docker run --rm lensadata-frontend-test sh -c "npm run lint && npx tsc --noEmit && npm run build"
   e. Update status milestone di AMMAN_REQUIREMENTS/requirements.md dan ringkasan di MEMORY.md.
   f. Commit git terpisah per milestone, mis:
      git add -A && git commit -m "feat(m0): semantic views, security info and policies applied"

7. PENANGANAN BLOCKER:
   - Jika suatu test gagal, debug & perbaiki maksimal 4 percobaan per masalah.
   - Jika ada blocker eksternal yang benar-benar tidak bisa diselesaikan tanpa manusia
     (mis. privilege Snowflake kurang, Organizational Listings belum aktif, atau container
     tidak bisa mengakses internet), catat detail blocker di AMMAN_REQUIREMENTS/EXECUTION_REPORT.md,
     pastikan unit/mock tests tetap lulus, lalu lanjutkan ke milestone berikutnya bila tidak terblokir.
   - Live IdP SSO pada M4 memang sengaja di-skip; cukup pastikan mock OIDC server tests lulus 100%.

8. LAPORAN AKHIR:
   Setelah semua milestone selesai (atau bila berhenti karena blocker fatal), tulis ringkasan lengkap di
   AMMAN_REQUIREMENTS/EXECUTION_REPORT.md berisi:
   - Status tiap milestone (M0–M5): DONE / PARTIAL / BLOCKED
   - Commit hash per milestone
   - Daftar migrasi yang ditambahkan & diterapkan
   - Output ringkas hasil test terakhir (pytest, go test, eslint/tsc/vite build)
   - Daftar hal yang masih perlu verifikasi manual oleh manusia (mis. live Snowflake privileges & setup IdP SSO)
```

---

## 4. Opsional: Menjalankan Per Milestone (Jika Ingin Lebih Terkontrol)

Kalau kamu ingin memantau atau menghentikan di tengah jalan, jalankan prompt lebih pendek seperti ini:

```text
Baca MEMORY.md dan AMMAN_REQUIREMENTS/requirements.md.
Eksekusi AMMAN_REQUIREMENTS/prompt_m0_semantic_views_and_security.md hingga seluruh DoD dan
verification gate Docker (worker pytest, backend go vet+test, frontend lint+tsc+build) lulus.
Commit hasil ke branch aktif. Jangan tanya hal yang sudah terkunci di prompt.
```

Ganti nama file prompt sesuai urutan (`prompt_m1_...`, `prompt_m2_...`, dst).

---

## 5. Checklist Pagi Hari Setelah Agent Selesai

1. Buka `AMMAN_REQUIREMENTS/EXECUTION_REPORT.md` untuk melihat status M0–M5 dan daftar blocker/manual check.
2. Cek riwayat commit: `git log --oneline -n 10`.
3. Pastikan semua container sehat: `docker compose -f deploy/docker-compose.yaml --env-file .env ps`.
4. Uji cepat di browser `http://localhost:3000`:
   - **Settings → Ingestion**: klik **Test Connection** & **Run Now** pada service Snowflake (cek capability `SEMANTIC VIEWS`, `POLICY_REFERENCES`, `GRANTS_TO_ROLES`, `INTERNAL MARKETPLACE`).
   - **Explore → pilih tabel dengan policy** (mis. `TBL_DP_OPERATOR_EMPLOYEE`): cek tab **Security**, badge **Masked** di **Schema**, tab **Sample Data**, tab **Data Quality** (`DQ_CURRENT_SCORE`), dan **Lineage** provenance badge.
   - **Marketplace** (`/marketplace`): cek produk yang di-ingest dari Snowflake Internal Marketplace.
   - **Logout → Login sebagai `viewer@lensadata.local` (Business User)**: pastikan langsung masuk ke `/marketplace` dan membuka `/explore` menghasilkan **403 Forbidden**.
5. Saat siap go-live produksi: ikuti `AMMAN_REQUIREMENTS/sso_setup_runbook.md` untuk menyambungkan IdP SSO nyata (Entra ID / Okta / Snowflake OAuth) dan set `APP_ENV=production`, `AUTH_MODE=oidc`, `COOKIE_SECURE=true`.
