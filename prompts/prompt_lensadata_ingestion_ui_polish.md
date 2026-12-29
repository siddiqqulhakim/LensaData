# Prompt Eksekusi — LensaData UI Polish: Snowflake Ingestion Config & Run Log Viewer (Standar DataHub / OpenMetadata)

> **Konteks:** Pada hasil screenshot terbaru halaman **Settings → Ingestion** (`frontend/src/pages/ingestion.tsx`), secara fungsional konektor Snowflake dan lineage sudah berjalan dengan baik, namun tampilannya masih terasa sempit dan bising dibanding DataHub/OpenMetadata:
> 1. **Modal Edit Service terlalu sempit (`~520px`):** input `PASSWORD ENV VAR NAME` (`SNOWFLAKE_AMMAN_`), `DATABASES INCLUDE` (`DEV_ENT_AMMAN`), dan `SCHEMAS EXCLUDE` (`INFORMATION_S(`) terpotong; label toggle membungkus 2 baris; `CONNECTION LOG` di dalam modal memecah kata (`ACCOUNTADM / IN`, `passw / ord`, `wa / rehouse`).
> 2. **Form datar tanpa pengelompokan:** tidak ada section heading (`Identity`, `Connection & Authentication`, `Scope Filters`, `Extraction Options`) atau deskripsi singkat pada toggle biaya/latency (mis. `Include Query History Lineage (24h)`).
> 3. **Test Connection terlalu verbose:** 17 baris log `DEBUG` langsung memenuhi modal, dan badge capability (`OBJECT_DEPENDENCIES available`, dll.) terlalu panjang dan datar.
> 4. **Run History toolbar menumpuk vertikal:** `All services`, `All statuses`, dan `Refresh` tersusun ke bawah di kanan sehingga membuang ruang kosong besar di kiri.
> 5. **Run Log default ke `ALL`:** 150 baris `DEBUG` (`sql_query` / `sql_done`) menenggelamkan 13 baris `INFO` penting, dan tidak ada `Search`, `Copy`, `Download`, atau `Expand` payload JSON.

> **Target:** Merombak UI **Edit/Add Service** dan **Run History / Run Log Viewer** menjadi **bersih, lega, terstruktur, dan nyaman dibaca** sekelas OpenMetadata & DataHub — **frontend-only** (tidak mengubah kontrak API atau migrasi database).

---

## 1. Aturan Wajib & Konvensi Repo

- **Zero native `<select>`:** tetap gunakan `SelectMenu` / komponen di `frontend/src/components/ui/pickers.tsx` (jangan introduce `<select>`).
- **Design system LensaData:**
  - Single accent hierarchy: `emerald-600` (`hover:bg-emerald-700`) untuk CTA utama.
  - Status semantics (dari `frontend/src/lib/badges.ts`): `completed`/`success`/`pass` = emerald, `failed`/`error` = rose, `warning`/`running`/`pending` = amber, `queued`/`skipped`/`disabled` = slate.
  - Mendukung light & dark mode penuh (`dark:` variants; Tailwind v4).
- **Tidak menyentuh backend/DB/OpenAPI:** gunakan payload & tipe yang sudah ada di `frontend/src/api/client.ts` dan `schema.d.ts` (service config, `test_connection` response/capabilities/logs, `ingestion_runs` + run logs).
- **Validasi akhir:** `npm run lint` (0 errors), `npx tsc --noEmit`, `npm run build` di container frontend, serta verifikasi manual visual light/dark mode.

---

## 2. Redesign Form Add / Edit Service (Snowflake & dbt)

### 2.1 Perlebar Wadah: Drawer / Modal Lebar (`max-w-3xl` atau `max-w-4xl`)
Di `frontend/src/pages/ingestion.tsx` (atau ekstrak komponen terpisah `frontend/src/components/ingestion/service-editor-drawer.tsx`):
- Ubah modal sempit saat ini menjadi **right-side Drawer lebar (`w-full max-w-3xl`)** atau **Modal besar (`max-w-4xl max-h-[90vh] flex flex-col`)** dengan:
  - **Sticky Header:** Judul (`Edit Service — Snowflake Ilham` / `Add Service`), sub-label FQN service slug + badge source (`snowflake` / `dbt`), dan tombol tutup `×`.
  - **Scrollable Body (`overflow-y-auto px-6 py-5 space-y-6`):** tidak ada horizontal overflow dan **tidak ada input yang memotong teks** pada `DEV_ENT_AMMAN_DATA`, `INFORMATION_SCHEMA`, maupun `SNOWFLAKE_AMMAN_PASSWORD`.
  - **Sticky Footer:** `Test Connection` di kiri (untuk Snowflake, loading spinner + disable saat running), `Cancel` dan `Save Changes` (`bg-emerald-600`) di kanan.

### 2.2 Pengelompokan 4 Section Card yang Rapi
Gunakan card/section ringan (`rounded-lg border border-slate-200 dark:border-slate-800 p-4 space-y-4`) dengan judul uppercase kecil (`text-xs font-semibold uppercase tracking-wider text-slate-500`) + 1 baris deskripsi tipis:

1. **Identity**
   - Grid 2 kolom: `Name (slug)` (readonly/disabled saat Edit, dengan helper `^[a-z0-9_$-]+$`) & `Display Name`.
   - Full width: `Description`.
2. **Connection & Authentication** (khusus Snowflake)
   - Grid 2 kolom: `Account` (helper: `org-account, e.g. abc123.ap-southeast-3.aws`) & `Username`.
   - Grid 2 kolom: `Role` & `Warehouse`.
   - Baris Auth: `Auth Type` (`SelectMenu` ~40% lebar) + `Password Env Var Name` (~60% lebar) — taruh badge `Configured` / `Not found in .env` **di sebelah label atas** (sejajar `PASSWORD ENV VAR NAME`), **bukan di dalam baris yang sama dengan input**, supaya nama env var panjang (`SNOWFLAKE_AMMAN_PASSWORD`) tampil utuh 100%!
   - Hint pendek di bawah: `Only the environment variable name is stored. The value stays in .env.`
3. **Scope Filters**
   - Ubah dari 3 kolom sempit menjadi **3 baris penuh atau grid 2 kolom** (`Databases Include` full width atau `col-span-2`, lalu `Schemas Exclude` dan `Tables Exclude` berdampingan 2 kolom).
   - Input comma-separated boleh memakai `min-w-0 w-full font-mono text-xs` agar nilai panjang seperti `DEV_ENT_AMMAN_DATA` dan `INFORMATION_SCHEMA` selalu terbaca jelas.
4. **Extraction Options**
   - Gunakan daftar baris `divide-y` (mirip halaman Settings OpenMetadata), **bukan** kotak-kotak 2 kolom yang membuat label wrapping 2 baris:
     - **Include Views** — `Extract standard, materialized, and secure views.`
     - **Include DDL** — `Fetch object DDL via GET_DDL for SQL preview and lineage parsing.`
     - **Include PK/FK Constraints** — `Ingest primary and foreign keys from SHOW KEYS.`
     - **Include Object Tags** — `Sync Snowflake governance tags into the unified tag catalog.`
     - **Include Query History Lineage (24h)** — `Parse CTAS/INSERT/MERGE from ACCOUNT_USAGE.QUERY_HISTORY (uses extra warehouse credits & 45–180m latency).`
   - Setiap baris: kiri judul (`text-sm font-medium`) + 1 baris deskripsi (`text-xs text-slate-500`), kanan toggle switch (single line, tidak pernah patah).

### 2.3 Hasil *Test Connection* ala OpenMetadata (Checklist, Bukan Terminal Dump)
Ganti blok hijau panjang berisi 17 baris `DEBUG` log menjadi **ringkasan terstruktur**:
- **Header status:** ikon `CheckCircle2` (emerald) / `XCircle` (rose) + teks ringkas `Connected as SIDDIQQULHAKIM · Role ACCOUNTADMIN`.
- **Capability Checklist Grid (2 kolom compact):** setiap capability ditampilkan sebagai baris kecil dengan ikon status:
  - `✓ GET_DDL`
  - `✓ TAG_REFERENCES`
  - `✓ OBJECT_DEPENDENCIES`
  - (jika gagal/false: `⚠` amber atau `✗` rose dengan 1 baris pesan singkat dari backend).
- **Connection Log disembunyikan secara default!** Taruh tombol/accordion tipis di bawah checklist: `Show connection log (17 entries)` (tertutup secara default, hanya otomatis terbuka jika test **gagal**).
- Ketika dibuka, gunakan komponen **Structured Log Viewer** (bagian 3.3 di bawah) dengan lebar penuh (`w-full`, `overflow-x-auto`, **jangan `break-all`**).

---

## 3. Redesign Run History & Run Log Viewer

### 3.1 Toolbar Filter 1 Baris Horizontal
Di tab **Runs** (`frontend/src/pages/ingestion.tsx`):
- Letakkan judul `Run History` (plus jumlah run) di kiri, dan seluruh kontrol filter sejajar **1 baris horizontal** di kanan (`flex flex-wrap items-center justify-between gap-3`):
  - `All services` (`SelectMenu`, `w-44 h-9`)
  - `All statuses` (`SelectMenu`, `w-40 h-9`)
  - `Refresh` (`Button variant="outline" size="sm" h-9` dengan ikon `RefreshCw`)
- **Jangan** biarkan ketiga kontrol menumpuk vertikal.

### 3.2 Kolom Tabel Run History Lebih Scannable
Pastikan kolom berikut sejajar dan tidak overflow di desktop 1280px+:
- Chevron expand (`w-8`)
- `Service / Run` (nama service bold + `run_id` pendek monospace `text-xs text-slate-500` dengan tooltip full ID & tombol copy halus saat hover)
- `Source` (badge `snowflake` / `dbt`)
- `Status` (badge semantic emerald/amber/rose/slate)
- `Upserted` (tabular-nums)
- `Enriched` (tabular-nums)
- `Stale` (tabular-nums)
- `Edges` — tampilkan 2 baris ringkas yang jelas: **`14 table`** (`text-sm font-medium`) dan **`43 col`** (`text-[11px] text-slate-500`), bukan `14 / +43 col`.
- `Duration` (mis. `4.2 s` / `1m 12s`)
- `Started` (relative time + tooltip full datetime WITA/local)

### 3.3 Komponen Reusable `<StructuredLogViewer />`
Buat komponen baru `frontend/src/components/ingestion/structured-log-viewer.tsx` dan gunakan **di dua tempat**:
1. Expanded **Run Log** di tab `Runs`.
2. Toggle `Show connection log` di dalam Drawer **Test Connection**.

**Spesifikasi UX `<StructuredLogViewer />`:**
1. **Default filter = `INFO` (sembunyikan `DEBUG` secara default!):**
   - Level filter tabs di header bar: `INFO+` (**default aktif**), `WARNING`, `ERROR`, `DEBUG`, `ALL` — masing-masing menampilkan angka jumlah baris (mis. `INFO+ 13`, `DEBUG 150`, `WARNING 1`, `ERROR 0`).
   - Saat user membuka Run Log, yang langsung terlihat adalah 13 baris penting (`snowflake_job_started`, `snowflake_run_started`, `snowflake_connected`, ringkasan aset/edges, warning, completed) — bukan 150 baris noise `sql_query`!
   - Jika tidak ada baris pada filter aktif (mis. `ERROR 0`), tampilkan empty state halus: `No error logs for this run.`
2. **Kontrol toolbar lengkap di kanan header bar:**
   - **Search input compact** (`placeholder="Filter logs…"`, filter berdasarkan event name, logger, atau isi payload).
   - **Copy** button (menyalin baris log yang sedang tampil terfilter sebagai plain text + toast `Copied`).
   - **Download** button (unduh file `.log` / `.txt` bernama `<run_id>.log` via Blob URL).
   - **Fullscreen / Expand height** toggle (beralih antara `max-h-[420px]` dan `max-h-[80vh]` atau modal fullscreen).
3. **Format baris log yang bersih & tidak pecah kata:**
   - Background gelap tenang (`bg-slate-950 text-slate-200`, `font-mono text-[12px] leading-relaxed`).
   - Grid/flex horizontal dengan `min-w-0` dan `whitespace-pre` / `overflow-x-auto` (**DILARANG `break-all`** agar `ACCOUNTADMIN`, `password`, `warehouse` tidak pernah terpotong di tengah kata!):
     - Timestamp (`text-slate-500 shrink-0 tabular-nums`) — format `HH:mm:ss.SSS`
     - Level pill fixed-width (`w-[56px] text-center rounded text-[10px] font-semibold`): `INFO` (sky), `DEBUG` (slate), `WARN` (amber), `ERROR` (rose)
     - Event name (`font-semibold text-slate-100 shrink-0`)
     - Logger name tipis (`text-slate-500 text-[11px] shrink-0 hidden lg:inline`)
     - Ringkasan pesan 1 baris (`truncate text-slate-300`) — klik baris untuk **expand detail key-value / formatted JSON** (terutama untuk `sql_query` agar SQL bisa dibaca rapi dengan tombol `Copy SQL`).
4. **Ringkasan Run di atas Log (Run Summary Strip):**
   - Tepat di atas `<StructuredLogViewer />` saat baris Run di-expand, tampilkan 1 baris strip statistik ringkas (mis. `31 assets upserted · 0 enriched · 0 stale · 14 table edges · 43 column edges · 1 warning`) + jika ada `warnings[]`, tampilkan kartu warning amber ringkas yang mudah terbaca tanpa perlu mencari di dalam log!

---

## 4. Checklist File yang Diubah / Dibuat

- **Baru:** `frontend/src/components/ingestion/structured-log-viewer.tsx` (reusable log viewer dengan default `INFO+`, search, copy, download, expand JSON/SQL, fullscreen, no `break-all`).
- **Baru:** `frontend/src/components/ingestion/service-editor-drawer.tsx` (drawer lebar `max-w-3xl`, 4 section card, env-var badge di label atas, checklist Test Connection + collapsible raw log).
- **Diubah:** `frontend/src/pages/ingestion.tsx` (integrasi drawer baru, toolbar Run History 1 baris horizontal, kolom `Edges` `14 table / 43 col`, kolom `Duration`, expanded Run Summary Strip + warnings card + `<StructuredLogViewer />`).

*(Opsional: jika helper format durasi/relativeTime belum ada di `frontend/src/lib/`, gunakan yang sudah ada di repo — jangan duplikasi.)*

---

## 5. Verifikasi & Kriteria Lulus

1. Jalankan check frontend (Docker atau lokal):
   ```bash
   docker build -f frontend/Dockerfile --target builder -t lensadata-frontend-test ./frontend
   docker run --rm lensadata-frontend-test sh -c "npm run lint && npx tsc --noEmit && npm run build"
   ```
   - `eslint`: 0 errors.
   - `tsc --noEmit`: 0 errors.
   - `rg "<select" frontend/src`: 0 matches.
2. Rebuild frontend container:
   ```bash
   docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build frontend
   ```
3. **Cek visual manual di browser (desktop 1280px & 1440px, Light + Dark mode):**
   - **Edit Service — Snowflake:**
     - `SNOWFLAKE_AMMAN_PASSWORD`, `DEV_ENT_AMMAN_DATA`, dan `INFORMATION_SCHEMA` tampil utuh tanpa terpotong.
     - Semua toggle 1 baris dengan helper description singkat.
     - *Test Connection* menampilkan checklist capability ringkas, log tertutup default; saat dibuka tidak ada kata pecah (`ACCOUNTADM / IN`).
   - **Tab Runs:**
     - Filter `All services`, `All statuses`, dan `Refresh` sejajar **1 baris horizontal**.
     - Saat baris run di-expand, log langsung terbuka pada filter **`INFO+`** (13 baris penting terlihat, 150 baris `DEBUG` tersembunyi sampai diklik).
     - Tombol `Search`, `Copy`, `Download`, dan `Expand` berfungsi dengan benar.
     - Expand baris `sql_query` menampilkan SQL utuh dengan tombol `Copy SQL`.

## 6. Untuk semua perubahan yang dilakukan tolong update @README.md dan @MEMORY.md