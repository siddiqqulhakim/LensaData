# LensaData Security Testing & Local AI Pentest Guide ($0)

Panduan ini mencakup pengujian keamanan **100% gratis ($0 biaya API)** untuk LensaData sebelum rilis *open-source* maupun *deployment* internal perusahaan:

1. **Automated CI Security Baseline** (`.github/workflows/security.yml`)
2. **Local Docker Security Scan** (`scripts/security-scan.ps1` / `Makefile`)
3. **Local LLM (`Ollama` via Vulkan di AMD RX 6700 XT 12 GB VRAM / Windows) + OpenHack & PentAGI**

> **Aturan Keselamatan:** Selalu jalankan pengujian aktif (OWASP ZAP, Nuclei, OpenHack, PentAGI) **hanya terhadap instance lokal / staging dengan data & kredensial dummy**—jangan pernah mengarahkan pentest otonom ke database produksi atau kredensial Snowflake asli perusahaan.

---

## 1. Local Docker Security Baseline ($0, Tanpa LLM)

### Windows (PowerShell)
Pastikan Docker Desktop aktif.

```powershell
# Static scan: Gitleaks (git history) + Semgrep (SAST) + Trivy (fs/IaC/deps)
.\scripts\security-scan.ps1

# Termasuk scan Docker image lokal + DAST (OWASP ZAP OpenAPI + Nuclei)
# Pastikan stack LensaData sudah berjalan terlebih dahulu:
#   docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
.\scripts\security-scan.ps1 -IncludeImages -IncludeDast
```

### Linux / macOS / WSL
```bash
make security-scan
make security-dast
```

Seluruh laporan disimpan di `security-reports/` (sudah di-ignore di `.gitignore`).

---

## 2. Setup Ollama Lokal (AMD RX 6700 XT 12 GB VRAM + 32 GB RAM di Windows)

> **Catatan GPU AMD RDNA2 di Windows:** ROCm resmi di Windows tidak mendukung RX 6000 series (`gfx1031`). Gunakan backend **Vulkan** bawaan Ollama Windows—stabil, tanpa perlu WSL2 ROCm hack, dan langsung memanfaatkan 12 GB VRAM.

### Langkah 1 — Install & Konfigurasi Ollama
1. Pastikan driver **AMD Software: Adrenalin Edition** versi terbaru terpasang.
2. Unduh dan install **Ollama for Windows** dari [ollama.com](https://ollama.com/download/windows).
3. Atur Environment Variables (User/System) di Windows agar **context window 16k–32k** muat nyaman di 12 GB VRAM dan bisa diakses dari container Docker:

```powershell
[Environment]::SetEnvironmentVariable("OLLAMA_HOST", "0.0.0.0:11434", "User")
[Environment]::SetEnvironmentVariable("OLLAMA_FLASH_ATTENTION", "1", "User")
[Environment]::SetEnvironmentVariable("OLLAMA_KV_CACHE_TYPE", "q8_0", "User")
# Opsional: aktifkan jika punya iGPU + dGPU agar Vulkan selalu mengikat ke RX 6700 XT
# [Environment]::SetEnvironmentVariable("GGML_VK_VISIBLE_DEVICES", "0", "User")
```

4. Restart aplikasi Ollama dari system tray, lalu verifikasi dari PowerShell:
```powershell
Invoke-RestMethod http://localhost:11434/api/tags
```

### Langkah 2 — Tarik Model yang Paling Pas untuk 12 GB VRAM

```powershell
# Pilihan 1 (Utama): 100% muat di 12 GB VRAM, kuat baca Go/Python/TS & tool-calling
ollama pull qwen2.5-coder:14b
ollama pull qwen3:14b

# Pilihan 2 (Opsional, paling cepat & context 32k+ super lega)
ollama pull qwen3:8b

# Pilihan 3 (Opsional, MoE pintar — hanya 3B aktif per token, hybrid VRAM + RAM 32 GB)
ollama pull qwen3:30b-a3b
```

### Langkah 3 — Pastikan 100% GPU Aktif
```powershell
ollama run qwen3:14b "balas singkat: siap"
# Di terminal lain saat model aktif, jalankan:
ollama ps
```
Pastikan kolom `PROCESSOR` menampilkan **`100% GPU`** (atau sebagian besar GPU untuk `qwen3:30b-a3b`).

---

## 3. Setup OpenHack + Ollama Lokal (Audit Kode & API Harian)

**OpenHack** ([openhackai/OpenHack](https://github.com/openhackai/OpenHack)) sangat cocok untuk model lokal 14B karena bersifat *local-first* dan bisa diarahkan pada modul tertentu tanpa membebani *context window*.

1. Clone dan jalankan OpenHack sesuai README resminya di folder terpisah (di luar repo LensaData).
2. Di pengaturan provider LLM OpenHack, pilih **OpenAI-compatible / Ollama**:
   * **Base URL:** `http://localhost:11434/v1` (atau `http://host.docker.internal:11434/v1` jika dijalankan di dalam Docker)
   * **API Key:** `ollama` (nilai dummy)
   * **Model:** `qwen2.5-coder:14b` atau `qwen3:14b`
3. Arahkan scan secara terfokus (*scoped*) per area kritis LensaData agar cepat dan akurat:
   * **Scope A (Auth & RBAC):** `backend/internal/auth/`, `backend/internal/authz/`, `backend/internal/httpapi/admin_*.go`, `backend/internal/httpapi/approvals.go`
   * **Scope B (Secrets & Services):** `backend/internal/secrets/`, `backend/internal/httpapi/services_*.go`
   * **Scope C (Uploads, Docs & PII):** `backend/internal/httpapi/documentation.go`, `backend/internal/httpapi/ingestion_upload.go`, `backend/internal/httpapi/sample_data.go`
   * **Scope D (Python Worker):** `worker/src/metadata_worker/internal_server.py`, `worker/src/metadata_worker/snowflake/`

---

## 4. Setup PentAGI + Ollama Lokal (Uji Deployment & Infra Docker)

**PentAGI** ([vxcontrol/pentagi](https://github.com/vxcontrol/pentagi)) ideal untuk menguji **lapisan deployment** (Nginx reverse proxy, header keamanan, eksposur port, dan endpoint API yang aktif di container).

### Langkah 1 — Jalankan LensaData Lokal (Data Dummy)
```powershell
docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
```
Pastikan aplikasi dapat diakses di `http://localhost:3000` dan API di `http://127.0.0.1:8080/healthz`.

### Langkah 2 — Konfigurasi PentAGI ke Ollama Lokal
1. Clone `https://github.com/vxcontrol/pentagi` di direktori terpisah dan salin `.env.example` ke `.env`.
2. Konfigurasikan variabel Ollama di `.env` PentAGI:
   ```env
   OLLAMA_SERVER_URL=http://host.docker.internal:11434
   OLLAMA_SERVER_MODEL=qwen3:14b
   ```
3. Pastikan service container PentAGI memiliki `extra_hosts: ["host.docker.internal:host-gateway"]` agar dapat menjangkau Ollama (`:11434`) maupun LensaData (`:3000` / `:8080`).
4. Jalankan `docker compose up -d` di direktori PentAGI dan buka dashboard web-nya (default `https://localhost:8443`).

### Langkah 3 — Gunakan **Assistant Mode** + Prompt Terarah
Dengan model 14B lokal, selalu pilih **Assistant Mode** (konfirmasi per langkah) dan berikan target spesifik:

* **Prompt 1 — Hardening Nginx & Eksposur:**
  > Target: `http://host.docker.internal:3000`. Periksa HTTP response headers (CSP, X-Frame-Options, HSTS, Server banner), metode HTTP yang diizinkan, serta cek apakah ada path sensitif atau error stacktrace yang terekspos di `/api/v1/*` tanpa sesi login.
* **Prompt 2 — Uji Fail-Closed Production Mode:**
  > Target: `http://host.docker.internal:3000` (saat LensaData dijalankan dengan `APP_ENV=production` dan `AUTH_MODE=oidc`). Verifikasi bahwa `/api/v1/auth/dev-users` dan `/api/v1/auth/dev-login` mengembalikan `404`, dan seluruh endpoint di bawah `/api/v1/catalog`, `/api/v1/admin`, `/api/v1/services`, serta `/api/v1/documentation` menolak akses tanpa cookie sesi valid (`401`).
* **Prompt 3 — Uji Isolasi Role (`norole` & `viewer`):**
  > Target: `http://host.docker.internal:3000` (mode dev dengan akun demo `norole@lensadata.local` dan `viewer@lensadata.local`). Coba akses endpoint mutasi (`/api/v1/admin/*`, `/api/v1/services`, `/api/v1/ingestion/dbt/upload`, `/api/v1/approvals/*/decision`) dan pastikan seluruhnya ditolak dengan `403`.

---

## 5. Checklist Uji Keamanan Sebelum Rilis Open-Source & Go-Live Internal

- [ ] **Git Hygiene:** `gitleaks` bersih pada *seluruh* riwayat commit (`.env` tidak pernah ter-track, hapus contoh domain perusahaan asli di `.env.example`).
- [ ] **SAST & Dependency:** Workflow `.github/workflows/security.yml` hijau (Semgrep, CodeQL, `govulncheck`, `pip-audit`, `npm audit`, Trivy).
- [ ] **Auth & Fail-Closed:** `APP_ENV=production` menolak `AUTH_MODE=dev|both`, `COOKIE_SECURE=true`, OIDC `state`/`nonce`/PKCE & `OIDC_ALLOWED_DOMAINS` aktif.
- [ ] **RBAC & Anti-Eskalasi:** Role dengan `users:manage` atau `roles:manage` (tanpa `admin:manage`) tidak dapat mengangkat diri menjadi `admin` atau menjadikan role berhak tinggi sebagai *default role*.
- [ ] **Kredensial Snowflake:** `POST /api/v1/services/test` tidak mengizinkan pemakaian ulang kredensial tersimpan lintas `account`/`username` berbeda; `SESSION_SECRET` & kunci enkripsi diputar dengan aman.
- [ ] **PII & Sample Data:** Kolom bertag PII / masked policy selalu ter-redaksi (`[REDACTED]`) baik di worker maupun di respons API.
- [ ] **HTTP Hardening:** Header keamanan terpasang di `frontend/nginx.conf`, PDF disajikan dengan `Content-Security-Policy: default-src 'none'; sandbox`, dan endpoint JSON dibatasi ukuran body-nya.
