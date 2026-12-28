# Prompt Eksekusi Refactor LensaData: Custom Dropdowns, Unified Tags (OpenMetadata-Style) & Asset Detail UX

> **Mode eksekusi langsung.** Semua path file, nama tabel, nomor migrasi, endpoint, dan baris kode di bawah sudah diverifikasi terhadap repo `siddiqqulhakim/LensaData` (latest migration: `00011_dedupe_catalog_columns.sql`). Langsung implementasikan tanpa menanyakan ulang keputusan desain yang sudah ditetapkan.

## Keputusan Arsitektur Final (Wajib Dipatuhi)
1. **Tidak ada kartu `Asset Health` di Right Rail.**
2. **Hanya 2 konsep pelabelan (model OpenMetadata): `Tags` dan `Glossary`.**
   - Tabel/konsep lama `classifications` & `asset_classifications` (`public`, `internal`, `confidential`, `restricted`, `pii`) **dilebur ke dalam `Tags`** sebagai 2 tingkat: **`tag_groups`** → **`tags`** → **`tag_assignments`**.
   - Jangan hapus tabel lama `classifications` / `asset_classifications` di migration `00012` dulu jika masih ada query/approval lama yang membacanya — migrasikan datanya secara idempotent ke tabel baru, jadikan `tag_groups`/`tags`/`tag_assignments` sebagai **source of truth** baru untuk UI dan endpoint baru, dan biarkan `GET /api/v1/governance/classifications` membaca kompatibilitas dari group `sensitivity` & `pii` (atau mark deprecated di OpenAPI).
3. **Nol native `<select>` tersisa di seluruh `frontend/src/`.** Semua 33 `<select>` yang ada wajib diganti dengan komponen custom popover/select.
4. **Seluruh UI menampilkan `domain_name` (`domains.display_name`), bukan `domain_slug`.** (`domain_slug` hanya boleh dipakai untuk key/warna badge atau query param URL).

---

## Tahap 1 — Database Migration `backend/db/migrations/00012_unified_tags_and_groups.sql`

Buat migration goose idempotent (ikuti format `-- +goose Up` / `-- +goose StatementBegin` seperti `00006_governance_core.sql`):

### 1.1 Tabel baru
```sql
CREATE TABLE IF NOT EXISTS tag_groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    mutually_exclusive BOOLEAN NOT NULL DEFAULT false,
    is_system BOOLEAN NOT NULL DEFAULT false,
    sort_order INT NOT NULL DEFAULT 100,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS tags (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    group_id UUID NOT NULL REFERENCES tag_groups(id) ON DELETE CASCADE,
    slug TEXT NOT NULL,
    fqn TEXT NOT NULL UNIQUE, -- format: <group_slug>.<tag_slug>, lowercase
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    color_key TEXT NOT NULL DEFAULT 'slate', -- green|blue|amber|orange|red|purple|sky|slate
    source TEXT NOT NULL DEFAULT 'manual', -- 'manual' | 'dbt'
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (group_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_tags_group_id ON tags (group_id);
CREATE INDEX IF NOT EXISTS idx_tags_fqn_lower ON tags (LOWER(fqn));

CREATE TABLE IF NOT EXISTS tag_assignments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    column_name TEXT NULL, -- NULL = asset-level, NOT NULL = column-level
    tag_id UUID NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    source TEXT NOT NULL DEFAULT 'manual', -- 'manual' | 'dbt' | 'propagated'
    propagated_from_asset_id UUID NULL REFERENCES catalog_assets(id) ON DELETE SET NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_tag_assignments
    ON tag_assignments (asset_id, COALESCE(column_name, ''), tag_id, source);
CREATE INDEX IF NOT EXISTS idx_tag_assignments_asset ON tag_assignments (asset_id);
CREATE INDEX IF NOT EXISTS idx_tag_assignments_tag ON tag_assignments (tag_id);
```

### 1.2 Seed `tag_groups` & `tags` + Backfill Data Lama (Idempotent)
1. Seed 4 system `tag_groups` (`ON CONFLICT (slug) DO NOTHING`):
   - `sensitivity` — name: `Sensitivity`, `mutually_exclusive = true`, `is_system = true`, `sort_order = 10`
   - `pii` — name: `PII`, `mutually_exclusive = true`, `is_system = true`, `sort_order = 20`
   - `dbt` — name: `dbt`, `mutually_exclusive = false`, `is_system = true`, `sort_order = 30`
   - `general` — name: `General`, `mutually_exclusive = false`, `is_system = true`, `sort_order = 40`
2. Seed tag dari tabel `classifications`:
   - `public` (`green`), `internal` (`blue`), `confidential` (`amber`), `restricted` (`orange`) → masuk ke group `sensitivity` dengan `fqn = 'sensitivity.' || code`.
   - `pii` → masuk ke group `pii` sebagai `slug = 'sensitive'`, `name = 'Sensitive'`, `fqn = 'pii.sensitive'`, `color_key = 'red'`. Tambahkan juga `pii.non_sensitive` (`Non-Sensitive`, `green`).
3. Backfill dari `asset_classifications` → `tag_assignments`:
   - Join `classifications` dengan mapping di atas; copy `asset_id`, `column_name`, `source`, `propagated_from_asset_id`, `created_by`, `created_at` (`ON CONFLICT DO NOTHING`).
4. Backfill free-form tags dari `catalog_assets.tags` (asset-level, `column_name = NULL`) dan `catalog_columns.tags` (column-level):
   - Normalisasi `slug = trim(both '_' from regexp_replace(lower(tag), '[^a-z0-9]+', '_', 'g'))` (skip kosong).
   - Masukkan ke group `general` (`fqn = 'general.' || slug`, `source = 'dbt'` jika asset punya `'dbt'` di `source_origin`, else `'manual'`).
   - Insert relasi ke `tag_assignments` (`ON CONFLICT DO NOTHING`).
5. `-- +goose Down`: `DROP TABLE IF EXISTS tag_assignments; DROP TABLE IF EXISTS tags; DROP TABLE IF EXISTS tag_groups;`.

---

## Tahap 2 — Backend API (`backend/internal/httpapi/`)

### 2.1 Pastikan `domain_name` selalu dikembalikan di detail asset
- File: `backend/internal/httpapi/catalog.go` (handler `handleCatalogAssetByFQN` & `handleCatalogAssetDetail`) dan `backend/db/queries/catalog.sql`.
- Pastikan query melakukan `LEFT JOIN domains d ON d.id = a.domain_id` dan mem-project `d.display_name AS domain_name`.
- Regenerate sqlc jika proyek memakai `sqlc generate`.

### 2.2 Tambahkan endpoints Tag Groups, Tags & Tag Assignments
- Daftarkan di `backend/internal/httpapi/routes.go` di dalam grup `authMW.Require`:
  - `GET /api/v1/tag-groups` — list semua group beserta `tags[]` dan `usage_count` (total row unik di `tag_assignments`).
  - `POST /api/v1/tag-groups` (`admin:manage` atau `metadata:write`) — create group (`slug`, `name`, `description`, `mutually_exclusive`).
  - `PATCH /api/v1/tag-groups/{id}` — update `name`, `description`, `mutually_exclusive`, `sort_order`.
  - `DELETE /api/v1/tag-groups/{id}` — block jika `is_system = true` (`409 Conflict`).
  - `GET /api/v1/tags` — query params: `group_id`, `group_slug`, `q`. Return list tag beserta info group dan `usage_count`.
  - `POST /api/v1/tags` — create tag (`group_id`, `slug` optional auto-from-name, `name`, `description`, `color_key`). Hitung `fqn = group.slug + "." + tag.slug`.
  - `PATCH /api/v1/tags/{id}` — update `name`, `description`, `color_key`.
  - `DELETE /api/v1/tags/{id}` — hapus tag (cascade `tag_assignments`).
  - `POST /api/v1/catalog/assets/{id}/tags` — body: `{ tag_id, column_name?: string | null, replace_in_group?: boolean }`.
    - Permission check: ikuti aturan `metadata:write` / domain role yang sama dengan `handleAssetEdits`.
    - **Enforcement `mutually_exclusive`:** Jika `tag_group.mutually_exclusive == true` dan target (`asset_id`, `COALESCE(column_name,'')`) sudah punya tag lain dari group yang sama:
      - Jika `replace_in_group == true` → hapus assignment lama di group tsb lalu insert tag baru dalam 1 transaksi DB.
      - Jika `replace_in_group == false` → return `409 Conflict` (`code: "mutually_exclusive_tag_conflict"`) beserta tag yang sedang aktif.
  - `DELETE /api/v1/catalog/assets/{id}/tags/{tag_id}?column_name=...` — unlink tag dari asset atau kolom.
- Sertakan array `asset_tags[]` (level asset) dan `tags[]` terstruktur pada masing-masing `columns[]` di response `GET /api/v1/catalog/assets/by-fqn/{fqn}` dan `GET /api/v1/catalog/assets/{id}`:
  - Setiap item berisi: `{ id, fqn, name, slug, group_id, group_slug, group_name, color_key, mutually_exclusive, source }`.
- Pertahankan dukungan filter `tag` di `GET /api/v1/catalog/assets` agar mencocokkan **baik** `tag_assignments` (by `tags.fqn` atau `tags.slug`) **maupun** fallback kolom lama `catalog_assets.tags` selama masa transisi.
- Update `POST /api/v1/ingestion/events` (dbt ingest path): saat menerima tag model/kolom dari `manifest.json`, upsert tag ke group `dbt` (`source='dbt'`) dan insert ke `tag_assignments` tanpa menghapus tag `source='manual'`.

### 2.3 Kompatibilitas lama
- `GET /api/v1/governance/classifications`: kembalikan tag dari group `sensitivity` & `pii` (mapped ke shape lama) agar tidak mematahkan approval/test lama.
- `POST /api/v1/catalog/assets/{id}/edits` & `governance-requests`: tetap jalan, sinkronkan ke `tag_assignments` bila ada perubahan tag/classification legacy.

### 2.4 OpenAPI & Schema TypeScript
- Update `api/openapi.yaml` untuk seluruh endpoint `/tag-groups`, `/tags`, `/catalog/assets/{id}/tags`, serta field `domain_name` dan `tag_assignments` terstruktur.
- Jalankan `cd frontend && npm run generate:api` untuk meng-update `frontend/src/api/schema.d.ts`.

---

## Tahap 3 — Frontend Design System: Custom Dropdown & Font Inter

### 3.1 Dependencies & Font
- Di `frontend/`: install `@radix-ui/react-popover` dan `@radix-ui/react-select` (kompatibel dengan React 19 & Tailwind v4 yang terpasang di `frontend/package.json`).
- Di `frontend/index.html`: tambahkan Google Fonts `Inter` (`wght@400;500;600;700`).
- Di `frontend/src/index.css` baris 6: ubah menjadi:
  ```css
  --font-sans: "Inter", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  ```

### 3.2 Komponen Reusable Baru di `frontend/src/components/ui/pickers.tsx` (export dari `@/components/ui/pickers`)
1. **`SelectMenu`**:
   - Berbasis `@radix-ui/react-select`.
   - Trigger: `h-9` (atau `size="sm"` → `h-8`, `size="md"` → `h-10`), `rounded-lg border border-slate-200 bg-white px-3 text-[13px] font-medium text-slate-700 hover:border-slate-300 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200`, custom `ChevronDown`.
   - Content popover: `z-50 min-w-[var(--radix-select-trigger-width)] rounded-lg border border-slate-200 bg-white p-1 shadow-lg dark:border-slate-700 dark:bg-slate-900`, item aktif ber-checkmark emerald, hover `bg-slate-100 dark:bg-slate-800`.
   - **Props**: `value`, `onValueChange`, `options: Array<{ value: string; label: string; description?: string; badge?: ReactNode }>`, `placeholder`, `disabled`, `size`, `className`, `ariaLabel`.
2. **`SearchableCombobox`**:
   - Berbasis `@radix-ui/react-popover` + input search di bagian atas popover.
   - Mendukung: `avatar?: boolean` (lingkaran inisial 20px untuk `Owner`/`Steward`), `badge?: string` (mis. `placeholder`), keyboard nav (`↑/↓/Enter/Esc`), empty state `"No results"`, dan tombol clear / opsi `"Inherit from domain (<domain_name>)"`.
3. **`MultiTagPicker`**:
   - Berbasis `@radix-ui/react-popover` + search input.
   - Menampilkan semua tag dikelompokkan berdasarkan `tag_groups`:
     - Tampilkan nama group + pill halus `Exclusive` bila `mutually_exclusive === true`.
     - Klik tag → toggle assign/unassign (`replace_in_group: true` otomatis untuk group `mutually_exclusive`).
     - Jika ada permission `metadata:write`, sediakan shortcut link kecil `"Manage tags"` → `/tags`.
4. **`GlossaryTermPicker`**:
   - Berbasis `@radix-ui/react-popover` + search input ke daftar `/api/v1/glossary/terms`.
   - Toggle link/unlink term (warna pill berbeda dari tag, mis. violet/indigo).
5. **`TagChip`** & **`GlossaryChip`**:
   - `TagChip`: pill warna dari `color_key` + dot kecil; untuk group `sensitivity`/`pii`, tampilkan label `<Group>.<Tag>` (atau `<Tag>` dengan tooltip `<Group>: <desc>`). Opsional tombol `×` jika editable.
   - `GlossaryChip`: klik label → `<Link to="/glossary/:id">` (buka halaman definisi term), opsional tombol `×` jika editable.

### 3.3 Penggantian Semua 33 Native `<select>` (Checklist Exact Per File)
Ganti **seluruh** tag `<select>` berikut (tidak boleh ada `<select` tersisa):
- `frontend/src/pages/asset-detail.tsx` — lines `451` (sort columns), `679` (owner), `692` (steward), `704` (tier), `716` (certification)
- `frontend/src/components/quality-explorer.tsx` — lines `551` (dimension), `555` (severity), `559` (blocking), `564` (level), `569` (status), `703` (rows per page)
- `frontend/src/pages/discover.tsx` — lines `266, 317, 324, 331, 399`
- `frontend/src/pages/glossary.tsx` — lines `95, 105, 214`
- `frontend/src/pages/glossary-detail.tsx` — lines `248, 259, 282`
- `frontend/src/pages/domains.tsx` — lines `206, 213`
- `frontend/src/pages/settings-users.tsx` — lines `169, 173, 278, 281`
- `frontend/src/pages/ingestion.tsx` — line `190`
- `frontend/src/pages/quality.tsx` — lines `82, 92, 98, 116, 122, 132`

Pastikan juga di toolbar `glossary.tsx` (dan toolbar list lainnya), input search dan dropdown filter memakai tinggi seragam (`h-10`) dan `items-center`.

---

## Tahap 4 — Sidebar Grouping & Halaman Baru `/tags`

### 4.1 `frontend/src/components/layout.tsx`
- Kelompokkan `navItems` menjadi 3 section (seperti OpenMetadata):
  - Utama (tanpa heading): `Dashboard` (`/dashboard`), `Explore` (`/explore`), `Domains` (`/domains`), `Data Quality` (`/quality`)
  - **`GOVERN`**: `Glossary` (`/glossary`), **`Tags`** (`/tags`, icon `Tags` dari `lucide-react`), `Approvals` (`/approvals`)
  - **`SETTINGS`**: `Settings` (`/settings`), `Users` (`/settings/users`, `admin:manage`), `Ingestion` (`/settings/ingestion`, `ingestion:run` atau `admin:manage`)

### 4.2 `frontend/src/App.tsx`
- Tambahkan route: `<Route path="/tags" element={<TagsPage />} />`

### 4.3 `frontend/src/pages/tags.tsx` (Halaman Baru)
- Layout 2 panel (`grid-cols-1 lg:grid-cols-12 gap-5`):
  - **Kiri (`lg:col-span-4`) — Tag Groups:** list group (`Sensitivity`, `PII`, `dbt`, `General`, + custom). Tampilkan badge kecil `Exclusive` jika `mutually_exclusive`, jumlah tag, dan tombol `+ New Group` (modal create/edit/delete; nonaktifkan hapus jika `is_system`).
  - **Kanan (`lg:col-span-8`) — Tags di group terpilih:** header deskripsi group + toggle edit group + tombol `+ New Tag`. Tabel tag: preview `TagChip`, `FQN`, `Description`, `Source` (`manual`/`dbt`), `Usage` (klik → `/explore?tag=<fqn>`), aksi edit/delete.

### 4.4 `frontend/src/pages/discover.tsx`
- Satukan filter `Classification` & `Tag` menjadi **1 filter `Tags`** berbasis grouped `MultiTagPicker`/`SearchableCombobox` dari `/api/v1/tag-groups`.

---

## Tahap 5 — Redesign `frontend/src/pages/asset-detail.tsx`

### 5.1 Header Asset: Horizontal Governance Metadata Strip
- Hitung `const domainLabel = asset.domain_name || asset.domain_slug || ''`.
- Di bawah judul tabel & FQN breadcrumb (sebelum tab bar), tambahkan **horizontal flex-wrap governance strip** yang ringkas dan anti-overlap:
  - **`Domain`**: `Badge` dengan `{domainLabel}`, `max-w-[240px] truncate`, `title={domainLabel}` (klik → `/explore?domain=<domain_slug>`).
  - **`Owner`**: chip dengan avatar inisial + nama (jika inherit: label `inherited` halus) → klik buka `SearchableCombobox` popover (`Inherit from domain (${domainLabel})` + daftar user).
  - **`Steward`**: sama seperti Owner.
  - **`Tier`**: label manusiawi via `SelectMenu` popover (`""` → `No tier`, `"tier_1"` → `Tier 1 (Critical)`, `"tier_2"` → `Tier 2 (Standard)`, `"tier_3"` → `Tier 3 (Low)`).
  - **`Certification`**: label manusiawi via `SelectMenu` popover (`"none"` → `None`, `"verified"` → `Verified`, `"deprecated"` → `Deprecated`).
  - **`Platform`**: read-only capitalize (`Snowflake`).
  - **`Materialization`**: read-only (`incremental`, `table`, `view`, `source`, `seed`).
  - **`Last run`**: read-only relative time + tooltip timestamp penuh (dan durasi `ms` jika ada).
- **Hapus** form `<select>` `Owner`/`Steward`/`Tier`/`Certification` dan `<div className="grid grid-cols-2 ...">` (`Domain`/`Platform`/`Materialization`/`Last run`) dari `<aside>` right rail (baris 673–735).

### 5.2 Right Rail (`<aside>`) — HANYA 2 Kartu (TANPA `Asset Health` & TANPA `Classifications`)
- **Dilarang menambahkan kartu `Asset Health`.**
- **Hapus kartu `Classifications`.**
- Hanya render **2 kartu asset-level**:
  1. **`Tags`** (asset-level): render list `TagChip` untuk `asset_tags` + tombol **`+ Tag`** yang membuka `MultiTagPicker` popover (save langsung ke `POST/DELETE /api/v1/catalog/assets/{id}/tags` + invalidate query).
  2. **`Glossary Terms`** (asset-level): render list `GlossaryChip` (`column_name == null`) + tombol **`+ Term`** yang membuka `GlossaryTermPicker` popover (tanpa dropdown pemilih kolom).

### 5.3 Tabel `Schema`: 2 Kolom Terpisah (`TAGS` & `GLOSSARY TERMS`)
- Ganti kolom `CLASSIFICATION & GLOSSARY` menjadi 2 kolom terpisah:
  `#` | `COLUMN` | `TYPE` | `DESCRIPTION` | `TAGS` | `GLOSSARY TERMS`
- **`TAGS`**: tampilkan maks 3 `TagChip` + tombol `+N more` (popover) + tombol compact `+ Tag` → buka `MultiTagPicker` untuk kolom tersebut (`column_name = col.name`).
- **`GLOSSARY TERMS`**: tampilkan maks 3 `GlossaryChip` (klik chip → `/glossary/:id`, tombol `×` jika editable) + tombol `+N more` + tombol compact `+ Term` → buka `GlossaryTermPicker` untuk kolom tersebut.
- **`DESCRIPTION`**: batasi tinggi tampilan dengan `line-clamp-3` + tombol kecil `Show more` / `Show less` jika panjang > 180 karakter.

---

## Tahap 6 — Rapikan Score Cards Data Quality (`frontend/src/components/quality-explorer.tsx`)
- Ganti blok `lg:grid-cols-12` baris `452–516` menjadi **1 baris simetris 6 kartu** (`grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6`):
  1. **Pass Rate** (ring SVG kompak + persen + `X / Y tests`)
  2. **Pass** (klik → toggle `status=pass`)
  3. **Fail** (klik → toggle `status=fail`)
  4. **Warn** (klik → toggle `status=warn`)
  5. **Error** (klik → toggle `status=error`)
  6. **Skipped** (klik → toggle `status=skipped`)
- **Hapus kartu besar `Blocking Tests` (`lg:col-span-3`)** dan **keluarkan `Not Run` dari grid kartu utama**.
- Tampilkan baris strip kompak tepat di atas toolbar filter berisi: `Total: X`, tombol toggle **`Blocking: X`** (untuk filter `blocking=true`), dan chip **`Not Run: X`** (**hanya dirender jika `s.not_run > 0`**).
- Ubah strip `DIMENSIONS` (baris `519–540`) menjadi pill kompak (`rounded-full px-2.5 py-1 text-xs`): nama dimension + badge angka count halus (hapus `min-w-[150px]` dan progress bar `bg-sky-400`).
- Pastikan dropdown filter (baris `551, 555, 559, 564, 569, 703`) sudah memakai `SelectMenu` / `SearchableCombobox` dari Tahap 3.

---

## Tahap 7 — Verifikasi Wajib
1. **Backend:**
   - Jalankan migrasi `00012` naik (`up`) dan cek idempotensi + backfill `classifications` & `catalog_assets.tags`/`catalog_columns.tags` ke `tag_groups`/`tags`/`tag_assignments`.
   - Tambahkan & jalankan test:
     - `mutually_exclusive` enforcement (`replace_in_group: false` → `409`, `replace_in_group: true` → ganti tag lama di group tsb).
     - CRUD `tag_groups` & `tags` (termasuk block delete `is_system = true`).
     - Assign/unassign tag & glossary term level asset dan kolom.
     - `domain_name` terisi di response `/by-fqn/{fqn}` dan `/{id}`.
2. **Frontend:**
   - Grep check: `rg "<select" frontend/src` harus **0 hasil**.
   - Jalankan `cd frontend && npm run generate:api && npm run lint && npm run typecheck && npm run build`.
3. **Visual / Smoke Test (Playwright):**
   - `/tags` — tampil group `Sensitivity`, `PII`, `dbt`, `General`, modal CRUD berfungsi.
   - `/table/amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_components/schema` — header menampilkan `Equipment & Haulage Operations` (bukan slug), custom popover dropdown terbuka rapi tanpa OS blue highlight, right rail **tanpa** `Asset Health` & **tanpa** `Classifications`, kolom `TAGS` dan `GLOSSARY TERMS` terpisah.
   - `/table/amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_f_gps_sensor/quality` & `/quality` — 1 baris simetris 6 kartu (status native dbt), tanpa lubang grid, strip `DIMENSIONS` rapi.
   - `/explore` & `/glossary` — semua dropdown filter memakai `SelectMenu`/`SearchableCombobox` dan sejajar vertikal.
   - Nomor migrasi exact 00012_unified_tags_and_groups.sql (lanjut dari 00011_dedupe_catalog_columns.sql) lengkap dengan DDL tag_groups, tags, tag_assignments, seed, dan backfill dari classifications, asset_classifications, catalog_assets.tags, serta catalog_columns.tags. 
   - Daftar exact 33 lokasi `<select>` beserta nomor baris di seluruh 9 file frontend (dengan verifikasi akhir `rg <select frontend/src` = 0 hasil). 
   - Endpoint, permission, aturan mutually_exclusive, update layout.tsx/App.tsx, halaman /tags, header governance strip (domain_name), right rail 2 kartu (tanpa Asset Health & tanpa Classifications), dan grid 6 kartu Data Quality native dbt.