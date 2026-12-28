# Prompt Perbaikan LensaData: Properties Rail & Data Quality Score Cards

Lakukan 4 perbaikan exact berikut di LensaData (berdasarkan inspeksi repo saat ini). Jangan ubah perilaku lain yang sudah berjalan.

## 1. Tampilkan Domain Name (bukan slug) di panel kanan `Properties`
- File target: `frontend/src/pages/asset-detail.tsx`
- Pastikan backend mengembalikan `domain_name` (kolom `display_name` dari tabel `domains`) pada endpoint detail asset (`/api/v1/catalog/assets/by-fqn/{fqn}` dan `/api/v1/catalog/assets/{id}`). Di `frontend/src/api/schema.d.ts:2643`, field `domain_name?: string | null` sudah terdaftar.
- Gunakan helper `const domainLabel = asset.domain_name || asset.domain_slug || ''`.
- Ubah baris 680 dan 693 (`Owner` & `Steward` select option):
  - `Inherit from domain{domainLabel ? \` (\${domainLabel})\` : ''}`
- Ubah `OwnerSourceHint` dan `OwnerSourceValue` (baris 683, 686, 696, 699) agar menampilkan `domainLabel` (bukan raw `domain_slug`) — boleh tetap pakai `domain_slug` hanya untuk parameter styling/warna `domainBadgeClass(asset.domain_slug)`.
- Ubah badge Domain (baris 726) agar merender `{domainLabel}`, bukan `{asset.domain_slug}`.

## 2. Rapikan styling Dropdown & Tipografi pada `Owner`, `Steward`, `Tier`, `Certification`
- File target: `frontend/src/pages/asset-detail.tsx` dan `frontend/src/index.css`
- Buat komponen kecil atau styling select yang lebih modern di `asset-detail.tsx`:
  - Perbarui `selectCls` (baris 95–96) dengan:
    `appearance-none h-9 w-full rounded-lg border border-slate-200 bg-white pl-3 pr-8 text-[13px] font-medium text-slate-800 shadow-2xs transition-colors hover:border-slate-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-500/30 focus-visible:border-emerald-500 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100`
  - Bungkus setiap `<select>` (baris 679, 692, 704, 716) dengan `<div className="relative">` dan tambahkan icon `ChevronDown` dari `lucide-react` di `pointer-events-none absolute right-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400`.
  - Rapikan label `<option>` agar human-readable (value tetap sama):
    - Tier (baris 705–708): `""` → `"No tier"`, `"tier_1"` → `"Tier 1 (Critical)"`, `"tier_2"` → `"Tier 2 (Standard)"`, `"tier_3"` → `"Tier 3 (Low)"`.
    - Certification (baris 717–719): `"none"` → `"None"`, `"verified"` → `"Verified"`, `"deprecated"` → `"Deprecated"`.
    - Read-only view Tier/Certification: gunakan label human-readable yang sama.
  - Untuk label field di `RailField`, gunakan `text-[11px] font-semibold uppercase tracking-wider text-slate-500`.
- Di `frontend/src/index.css` (baris 6) dan `frontend/index.html`, tambahkan font **Inter** (dengan fallback `ui-sans-serif, system-ui, ...`) agar teks UI dan dropdown terlihat lebih crisp.

## 3. Perbaiki Layout `Domain`, `Platform`, `Materialization`, `Last run` agar tidak pernah tumpang tindih
- File target: `frontend/src/pages/asset-detail.tsx` (baris 725–733)
- Ganti `<div className="grid grid-cols-2 gap-3 ...">` saat ini menjadi **definition list vertikal (label kiri, value kanan)** agar aman untuk nama domain yang panjang di panel `xl:w-80`:

```tsx
<dl className="divide-y divide-slate-100 border-t border-slate-100 pt-1 text-xs dark:divide-slate-800 dark:border-slate-800">
  <div className="flex items-center justify-between gap-3 py-2">
    <dt className="shrink-0 text-slate-500">Domain</dt>
    <dd className="min-w-0 text-right">
      {asset.domain_slug ? (
        <Badge variant="palette" className={cn('max-w-full truncate', domainBadgeClass(asset.domain_slug))} title={domainLabel}>
          {domainLabel}
        </Badge>
      ) : '—'}
    </dd>
  </div>
  <div className="flex items-center justify-between gap-3 py-2">
    <dt className="shrink-0 text-slate-500">Platform</dt>
    <dd className="truncate font-medium capitalize text-slate-800 dark:text-slate-200">{asset.platform}</dd>
  </div>
  <div className="flex items-center justify-between gap-3 py-2">
    <dt className="shrink-0 text-slate-500">Materialization</dt>
    <dd className="truncate font-medium text-slate-800 dark:text-slate-200">{asset.materialization ?? '—'}</dd>
  </div>
  <div className="flex items-center justify-between gap-3 py-2">
    <dt className="shrink-0 text-slate-500">Last run</dt>
    <dd className="truncate font-medium text-slate-800 dark:text-slate-200" title={asset.latest_run_at ? formatDateTime(asset.latest_run_at) : ''}>
      {asset.latest_run_at ? relativeTime(asset.latest_run_at) : '—'}
    </dd>
  </div>
  {asset.latest_run_duration_ms != null && (
    <div className="flex items-center justify-between gap-3 py-2">
      <dt className="shrink-0 text-slate-500">Duration</dt>
      <dd className="inline-flex items-center gap-1 font-medium tabular-nums text-slate-800 dark:text-slate-200">
        <Clock className="h-3 w-3 text-slate-400" />{Math.round(asset.latest_run_duration_ms)} ms
      </dd>
    </div>
  )}
</dl>
```

- Pastikan badge `Domain` memiliki `max-w-full truncate` dan `title={domainLabel}` sehingga teks panjang tidak pernah menembus batas kanan atau menabrak kolom lain.

## 4. Rapikan Grid Score Card Data Quality & Ikuti Status Bawaan dbt
- File target: `frontend/src/components/quality-explorer.tsx` (dan sesuaikan enum/filter di dropdown jika perlu)
- **Status bawaan dbt saja (5 status native):**
  - Gunakan status native dbt `run_results.json` sebagai kartu utama: **`pass`**, **`fail`**, **`warn`**, **`error`**, **`skipped`**.
  - Jangan jadikan `not_run` kartu KPI sejajar yang memakan slot grid (tampilkan sebagai info kecil/chip opsional **hanya jika `s.not_run > 0`**, dan tetap bisa dipilih di dropdown `Status` bila diperlukan).
- **Perbaiki layout grid agar 100% simetris (tanpa baris 4+3+bolong):**
  - Ganti blok baris 452–516 menjadi **1 baris seragam** (`grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6`):
    1. **Pass Rate** (ring kompak + `100.0%` + subtitle `19 / 19 tests`)
    2. **Pass** (klik untuk filter `status=pass`)
    3. **Fail** (klik untuk filter `status=fail`)
    4. **Warn** (klik untuk filter `status=warn`)
    5. **Error** (klik untuk filter `status=error`)
    6. **Skipped** (klik untuk filter `status=skipped`)
  - Semua 6 kartu punya tinggi yang sama (`p-3.5`), border halus, aksen dot/warna angka yang konsisten (`tabular-nums`), dan hover/active state jelas (klik ulang reset ke `All`).
  - Hapus kartu besar `Blocking Tests` (`lg:col-span-3`) yang memakan tempat di kanan. Pindahkan counter **`Blocking: X`** (clickable untuk toggle filter `blocking=true`) dan **`Not Run: X`** (tampil hanya jika `> 0`) ke baris strip kompak bersama **`Total: X`** tepat di atas toolbar filter.
- **Rapikan strip `DIMENSIONS` (baris 519–540):**
  - Ganti pill `min-w-[150px]` + progress bar tebal `bg-sky-400` menjadi chip pill kompak (`rounded-full px-2.5 py-1 text-xs`): nama dimension + badge angka count yang halus (`completeness 1`, `uniqueness 2`, dst.), tanpa bar biru panjang yang terlalu mencolok.

## Verifikasi
- Jalankan `npm run lint`, `tsc --noEmit`, dan `npm run build` di folder `frontend/`.
- Jalankan smoke test/screenshot di `/table/amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_components/schema` dan `/table/amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_f_gps_sensor/quality` (plus `/quality`) untuk memastikan:
  1. Domain tampil sebagai `"Equipment & Haulage Operations"` (bukan slug `equipment_haulage_operations`), dan tidak menabrak `snowflake`.
  2. Dropdown Owner/Steward/Tier/Certification rapi dengan label manusiawi & custom chevron.
  3. Score card Data Quality tampil dalam 1 baris simetris 6 kartu dengan status native dbt (tanpa ruang kosong bolong).
