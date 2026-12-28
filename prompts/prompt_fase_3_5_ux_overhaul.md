Lakukan **Fase 3.5 — UX Overhaul & Product Polish** di repositori `LensaData` (`C:\Users\msid9228\IdeaProjects\LensaData`) agar tampilan dan pengalaman pengguna setara dengan **DataHub / OpenMetadata** sebelum masuk ke konektor Snowflake.

> **Prasyarat wajib:** Baca `MEMORY.md` terlebih dahulu. Fokus pada perombakan **frontend UX/UI** berdasarkan audit kode aktual—jangan merusak kontrak API, RBAC default-deny, atau alur inline edit (*direct save* vs *approval 2-tahap*). Tambahan backend hanya jika benar-benar diperlukan (mis. endpoint read-only `GET /api/v1/catalog/assets/{id}/profile` bila belum ada).

## 1. Bersihkan Sisa Kode Lama & Standarisasi Bahasa
1. **Hapus file mati:** hapus `frontend/src/components/lineage-explorer.tsx` (1.325 baris yang sudah tidak dipakai sejak migrasi ke `lineage-flow.tsx`).
2. **Bersihkan sisa Next.js:** hapus baris `'use client'` di baris 1 `frontend/src/components/lineage-flow.tsx`.
3. **Perbarui teks sisa Fase 0:** ganti `"Fase 0 · dev mode"` di `frontend/src/components/layout.tsx` dan `"Platform foundation status — Fase 0 Control Plane."` di `frontend/src/pages/home.tsx` menjadi teks produk LensaData yang bersih (mis. versi/environment saja).
4. **Seragamkan bahasa UI (1 bahasa konsisten, jangan campur ID/EN):** gunakan **Bahasa Inggris profesional** di seluruh UI agar selaras dengan istilah OpenAPI, badges, dan *data engineering* (ganti `"Ajukan Istilah Baru"` → `"Propose Term"`, `"Simpan Perubahan"` → `"Save Changes"`, `"Simpan & Ajukan Approval"` → `"Submit for Approval"`, `"Batal"` → `"Discard"`, `"X perubahan belum disimpan"` → `"X unsaved changes"`, dst.).
5. **Tambahkan sistem Toast notification** ringan (sudut kanan bawah, auto-dismiss) untuk umpan balik *Save*, *Submit Approval*, *Error*, dan *Copy*, menggantikan banner teks statis.

## 2. Hidupkan Topbar Global Search + Command Palette (`Cmd+K`)
Perbaiki input mati di `frontend/src/components/layout.tsx` (baris 199–205):
- Klik pada search bar atau tekan **`Cmd+K` / `Ctrl+K`** membuka **Command Palette modal** (clean, keyboard-navigable dengan ↑/↓/Enter/Esc).
- Melakukan pencarian *debounced* (250 ms) secara paralel ke:
  - **`api.catalogAssets({ q, limit: 6 })`** (menampilkan nama, `asset_key`, badge `type`/`PII`/`certification`).
  - **`api.glossaryTerms({ q, limit: 5 })`** (menampilkan nama istilah, status, domain).
- Menekan `Enter` tanpa memilih item langsung mengarahkan ke `/discover?q=<query>`.

## 3. Rombak Dashboard (`/`, `frontend/src/pages/home.tsx`)
Jadikan `/` beranda ramah untuk **Tim Data, Data Steward/Owner, dan Pengguna Umum**:
- **Pindahkan kartu teknis/debug** (`API health /healthz`, `Effective permissions`, `Your role bindings`, dan tombol **`Test Ping Job`** River) ke halaman **`Admin`** (`frontend/src/pages/admin.tsx` — di tab/bagian *"System & Diagnostics"*).
- Isi Dashboard `/` dengan:
  1. **Hero Search Bar** yang menonjol di bagian atas (klik/ketik langsung ke `/discover?q=...` atau memicu Command Palette) + pintasan cepat (*Browse Assets*, *Glossary*, *Lineage*, *Quality*).
  2. **Governance Scorecard** visual dengan *progress bar* halus (`With Description %`, `With Owner %`, `With Steward %`, `Verified %`, jumlah `PII Assets`, `Approved Terms`, `Pending Approvals`).
  3. **Actionable Approvals widget** (menampilkan tiket yang menunggu keputusan user saat ini, langsung bisa diklik ke `/approvals/:id`).
  4. **Domain Cards** untuk domain yang boleh dibaca user (klik langsung memfilter `/discover?domain=<slug>`).
  5. **Attention Needed** (ringkas: daftar aset dengan status run `error`/`fail`, atau assertion DQ `fail`).

## 4. Redesign Halaman Discover (`/discover`, `frontend/src/pages/discover.tsx`)
Ubah tampilan dari toolbar padat + tabel admin polos menjadi layout **DataHub / OpenMetadata-style**:
- **Layout 2 kolom (responsive):**
  - **Kiri (Facet Filter Sidebar, ~240px, collapsible di mobile):** filter terstruktur per bagian (`Domain`, `Asset Type`, `Certification`, `Run Status`, `PII Only`, dan `Tag`) lengkap dengan tombol *"Clear all filters"* serta chip filter aktif di atas daftar hasil.
  - **Kanan (Main Results):**
    - Search bar lebar dan bersih di atas hasil + dropdown sort (`Relevance / Key`, `Name`, `Recently Updated`) + info jumlah hasil.
    - **Rich Result Cards** (bukan `<table>` sempit yang menumpuk semua badge di kolom `Type`):
      - Baris 1: ikon/badge `asset_type` + **Nama Aset** (link ke detail) + badge terpisah **`Verified`/`Deprecated`**, **`Tier`**, **`PII`**.
      - Baris 2: `asset_key` dalam `font-mono` halus + badge `domain` + badge `source_origin`.
      - Baris 3: **potongan deskripsi** (2 baris *line-clamp*; tampilkan teks lembut *"No description yet"* bila kosong).
      - Baris 4 (metadata footer): jumlah kolom, `owner` (nama/inisial avatar), `latest_run_status` badge, dan hingga 3 `tags`.
- Sinkronkan `qInput` dengan perubahan query param URL `?q=...` dari luar (mis. navigasi dari Command Palette atau tombol *Back*).
- Tambahkan **skeleton loading** dan **empty state** yang jelas (dengan tombol reset filter).

## 5. Rombak Halaman Detail Aset (`/discover/assets/:id`, `frontend/src/pages/asset-detail.tsx`)
1. **Perbaiki *sticky save bar*:** ganti `fixed inset-x-0 bottom-0` (yang saat ini menutupi sidebar kiri) menjadi **`sticky bottom-0 z-30`** di dalam container konten utama `<main>` (dengan background semi-transparan + `backdrop-blur` dan shadow halus di sisi atas).
2. **Layout *Main + Right Rail* (seperti DataHub/OM):**
   - Tambahkan **breadcrumb** di atas (`Discover / <domain> / <asset_name>`).
   - **Kolom utama (kiri, ~70%):** Header ringkas (nama, `asset_key`, copy button, badge tipe/origin/cert/tier/PII/DQ), **Deskripsi** (mode *read* yang nyaman, berubah jadi *textarea* rapi saat di-hover/klik), dan tab:
     - **`Columns`**: tambahkan **search box kolom**, *sort*, badge **PII/classification per kolom** dan **linked glossary term per kolom** (hapus hardcode `column_name: ''`!), serta inline edit deskripsi/tag per kolom.
     - **`Lineage`**: gunakan `LineageFlowExplorer` (React Flow) + kartu ringkasan **Impact Analysis** yang rapi.
     - **`SQL`**: tampilkan `meta.dbt.compiled_code` atau `meta.dbt.raw_code` dalam *code block* monospace rapi (dengan toggle *Compiled / Raw* dan tombol *Copy SQL*). Tampilkan empty state bersih jika aset bertipe `source`/`seed` tanpa SQL.
     - **`Profile`**: baca dari tabel `asset_profiles` (tambahkan endpoint read-only ringan `GET /api/v1/catalog/assets/{id}/profile` jika belum ada); jika belum ada data profiling, tampilkan empty state informatif siap untuk Fase 1B (Snowflake).
     - **`Governance`**: daftar penuh `Classifications` (`manual` vs `propagated` dengan asal propagasi) dan `Linked Glossary Terms`, mendukung pemilihan `column_name` opsional!
   - **Right Rail (kanan, ~30%):** kartu ringkas `Owner`, `Steward`, `Tier`, `Certification`, `Domain`, `Platform`, `Materialization`, `Tags`, dan `Last Run` — gunakan tampilan bersih *hover-to-edit* (bukan dinding `<select>` terbuka terus-menerus).
3. Tetap pertahankan 100% logika `base_edit_version`, *pending approval badge* per field, dan otorisasi `canDirect` (*Save Changes* vs *Submit for Approval*).

## 6. Perbaiki Halaman Lineage Standalone (`/lineage`, `frontend/src/pages/lineage.tsx`)
1. **Gabungkan 2 kontrol duplikat** (`input` pencarian + `<select>` dropdown) menjadi **1 searchable asset combobox** yang elegan (ketik nama/FQN → langsung muncul daftar & pilih).
2. Ubah input `Column (optional, for impact)` dari *free text* manual menjadi **`<select>` dropdown kolom** yang otomatis terisi dari kolom aset terpilih (plus opsi *"All columns (table-level)"*).
3. Rapikan tampilan **Impact Analysis** cards (tampilkan daftar *impacted assets* dengan level, domain, badge `PII` / `verified`, dan tombol lompat fokus).

## 7. Polish Halaman Glossary, Approvals, & Quality
- Pastikan semua halaman (`glossary.tsx`, `glossary-detail.tsx`, `approvals.tsx`, `approval-detail.tsx`, `quality.tsx`) memakai **bahasa Inggris konsisten**, *skeleton loading*, *empty state* yang membantu, dan komponen filter seragam (tidak ada `<select>` mentah dengan style berbeda-beda).
- Di halaman `approval-detail.tsx`, tampilkan petunjuk jelas bila tiket `glossary_update` terkena `409 conflict` (`base_version` usang) beserta tombol **Cancel** yang mudah dijangkau bagi pembuat/`admin`.

## 8. Verifikasi Penuh di Docker
1. Pastikan `frontend`: `npm run lint` (0 errors), `npx tsc --noEmit`, dan `npm run build` sukses di dalam Docker (`frontend/Dockerfile` target `builder`).
2. Jika menambah endpoint `/catalog/assets/{id}/profile`, perbarui `api/openapi.yaml`, jalankan `npm run generate:api`, `sqlc generate`, dan tambahkan unit/integration test Go.
3. Rebuild & jalankan stack: `docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build`.
4. **Checklist smoke test manual:**
   - Topbar `Cmd+K` mencari `fct` & istilah glossary lalu membuka halaman tujuan.
   - Dashboard `/` tidak lagi menampilkan kartu debug `GET /healthz` / `River Ping Job` (keduanya sudah pindah ke `/admin`).
   - `/discover` tampil dengan *facet sidebar* kiri + *result cards* kanan lengkap dengan deskripsi & filter aktif.
   - `/discover/assets/:id`: *sticky save bar* tidak menutupi sidebar kiri; tab `SQL`, `Profile`, `Columns` (PII/glossary per kolom), `Lineage`, dan `Governance` berjalan lancar; inline edit menyimpan langsung (`admin@`/`owner@`) atau mengajukan approval (`engineer@`).
   - `/lineage` hanya memakai 1 searchable combobox + dropdown kolom aset.
   - Tidak ada lagi campuran bahasa ID/EN atau file `lineage-explorer.tsx`.
5. Perbarui `MEMORY.md` mencatat perubahan Fase 3.5.
