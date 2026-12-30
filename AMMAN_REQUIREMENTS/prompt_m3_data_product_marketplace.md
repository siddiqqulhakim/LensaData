# Prompt Eksekusi — LensaData Milestone 3: Snowflake Internal Marketplace (Data Products)

> **Dokumen acuan:** `AMMAN_REQUIREMENTS/requirements.md` (§6 — Milestone 3).
> **Prasyarat:** Milestone 0 (`00021`), Milestone 1 (`00022`), dan Milestone 2 (`00023`) sudah selesai dan lulus test.
> **Menutup kebutuhan:** **#1 (penuh)**, **#2 (penuh)**, dan **#3 (penuh)**.
>
> **Keputusan terkunci (PENTING — berbeda dari draft awal):**
> - **Data Product / Marketplace HANYA boleh bersumber dari Snowflake — yaitu hasil ingest Internal Marketplace / Organizational Listings milik Snowflake!**
> - **JANGAN** membuat form CRUD manual untuk membuat Data Product baru di UI LensaData, dan **JANGAN** membuat produk otomatis dari dbt `meta.data_product`!
> - Sumber resmi ingestion Snowflake Internal Marketplace:
>   1. `SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE` + `DESCRIBE AVAILABLE LISTING <global_name>` (sisi konsumen Internal Marketplace).
>   2. `SHOW LISTINGS` + `DESCRIBE LISTING <name>` (sisi provider/owner listing di akun tersebut).
>   3. `INFORMATION_SCHEMA.LISTINGS` (`GLOBAL_NAME`, `NAME`, `TITLE`, `STATE`, `DISTRIBUTION='ORGANIZATION'`, `CREATED_ON`, `PUBLISHED_ON`) dan `TABLE(INFORMATION_SCHEMA.AVAILABLE_LISTINGS())`.
>   4. `SNOWFLAKE.ORGANIZATION_USAGE.LISTINGS` (opsional bila role punya `GLOBALORGADMIN` / `ORGANIZATION_SECURITY_VIEWER`).
>   5. Resolusi aset anggota melalui `SHOW GRANTS TO SHARE <share_name>` / `DESC SHARE <share_name>` (atau parsing `share`/`manifest` pada hasil `DESCRIBE LISTING`), dipetakan ke `catalog_assets.asset_key` (`<service>.<db>.<schema>.<name>` lowercase).
>   6. Opsional (default **`false`**): `fallback_tag_data_product` — hanya jika admin eksplisit menyalakan fallback untuk akun single-account trial yang tidak mengaktifkan Organizational Listings, baca objek yang bertag `TAG_DATA_PRODUCT` di **Snowflake** (bukan dbt!).
> - Produk yang dihapus/di-unpublish dari Snowflake ditandai **stale** (`deleted_in_source_at`), **tidak** di-hard-delete.
> - **DTO separation wajib:** `MarketplaceProductDetail` adalah DTO terpisah yang **tidak pernah** mengekspos `ddl`, `raw_code`, `compiled_code`, `grants`, atau internal ingestion warnings.
> - Selama M3 (sebelum M5), endpoint `/api/v1/marketplace/*` dijaga sesi login (`authMW.Require`), sehingga `viewer@` maupun `norole@` sudah bisa mengakses produk `published`/`public`. Di M5 tinggal diperketat dengan permission `marketplace:read`.

---

## 1. Aturan Wajib & Konvensi Repo

1. **Single source of truth Marketplace = Snowflake Internal Marketplace.** Tidak ada endpoint `POST/PATCH/DELETE /api/v1/data-products` manual. Satu-satunya mutasi produk adalah lewat pipeline ingestion Snowflake (`POST /api/v1/ingestion/events` dengan facet `metadata.lensadata_snowflake.marketplace_listings[]`).
2. **Kontrak schema sinkron 2 tempat:** `api/ingestion-schema.json` dan `backend/internal/httpapi/schema/ingestion-schema.json`.
3. **OpenAPI tunggal:** perbarui `api/openapi.yaml` lalu jalankan `cd frontend && npm run generate:api`.
4. **sqlc:** jalankan `sqlc generate` dari `backend/db`; gunakan explicit cast dan nama argumen `lim`/`off`.
5. **No native `<select>`** di frontend — pakai `SelectMenu`.
6. **Sanitasi XSS (tanpa `dangerouslySetInnerHTML`):** `frontend/package.json` saat ini tidak memiliki `dompurify`/`react-markdown`. Render deskripsi/markdown listing dari Snowflake menggunakan komponen React-node parser ringan yang aman (paragraf, heading, bullet list, code block, link terbatas `http://`/`https://`) — **JANGAN** gunakan `dangerouslySetInnerHTML`!
7. **Redaction PII ganda:** sample data di Marketplace wajib me-redact kolom `is_masked`, `pii.sensitive`, dan `sensitivity.restricted` (baik `manual` maupun `propagated`).
8. **Dependency YAML di worker:** `worker/pyproject.toml` saat ini belum menyertakan `pyyaml`. Karena `DESCRIBE [AVAILABLE] LISTING` mengembalikan `manifest_yaml` berformat YAML, tambahkan `pyyaml>=6.0.2` ke `worker/pyproject.toml` + perbarui `worker/uv.lock` (atau sediakan parser fallback aman bila build tanpa akses jaringan untuk section kunci `title`/`subtitle`/`description`/`usage_examples`/`categories`/`data_attributes`).
9. **Stateful checkpoint:** daftarkan fase `"marketplace_listings"` di `_run_ingest_snowflake_stateful` + `snowflake_checkpoint.py` (`clear_run()`) dan kirim batch `marketplace_listings` sebelum/pada trailing `finalize: true` event (Fase 4D).
10. **Nuke Assets:** tambahkan `data_product_queries`, `data_product_assets`, dan `data_products` ke `NukeAssetsTx` (`backend/internal/httpapi/nuke.go`) dan `TestNukeAssetsTx_Rollback`.
11. **Docker host Windows:** gunakan `docker compose -f deploy/docker-compose.yaml --env-file .env ...` dan restart `frontend` setelah recreate `api`.

---

## 2. Database — Migrasi `00024_data_products_marketplace.sql`

Buat `backend/db/migrations/00024_data_products_marketplace.sql` (idempotent + `-- +goose Down`):

### 2.1 Tabel `data_products`
```sql
CREATE TABLE IF NOT EXISTS data_products (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    service_id UUID NULL REFERENCES services(id) ON DELETE SET NULL,
    source_system TEXT NOT NULL DEFAULT 'snowflake_marketplace'
        CHECK (source_system IN ('snowflake_marketplace', 'snowflake_tag_fallback')),
    global_name TEXT NOT NULL UNIQUE,
    listing_name TEXT NOT NULL,
    slug TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL,
    subtitle TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'PUBLISHED',
    distribution TEXT NOT NULL DEFAULT 'ORGANIZATION',
    owner_name TEXT NULL,
    approver_contact TEXT NULL,
    support_contact TEXT NULL,
    share_name TEXT NULL,
    domain_id UUID NULL REFERENCES domains(id) ON DELETE SET NULL,
    categories TEXT[] NOT NULL DEFAULT '{}',
    business_needs TEXT[] NOT NULL DEFAULT '{}',
    data_attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    target_accounts JSONB NOT NULL DEFAULT '[]'::jsonb,
    manifest JSONB NOT NULL DEFAULT '{}'::jsonb,
    visibility TEXT NOT NULL DEFAULT 'public'
        CHECK (visibility IN ('public', 'internal', 'restricted')),
    published_on TIMESTAMPTZ NULL,
    source_updated_at TIMESTAMPTZ NULL,
    last_seen_run_id TEXT NULL,
    deleted_in_source_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_data_products_service_id ON data_products (service_id);
CREATE INDEX IF NOT EXISTS idx_data_products_state ON data_products (upper(state));
CREATE INDEX IF NOT EXISTS idx_data_products_domain_id ON data_products (domain_id);
CREATE INDEX IF NOT EXISTS idx_data_products_stale ON data_products (deleted_in_source_at);
CREATE INDEX IF NOT EXISTS idx_data_products_name_trgm ON data_products USING GIN (title gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_data_products_bm25
    ON data_products USING paradedb (title, subtitle, description, listing_name, global_name, categories);
```

### 2.2 Tabel `data_product_assets`
Menghubungkan listing Snowflake ke `catalog_assets` (hasil resolusi `share` / objek database dari Snowflake):
```sql
CREATE TABLE IF NOT EXISTS data_product_assets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id UUID NOT NULL REFERENCES data_products(id) ON DELETE CASCADE,
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    asset_fqn TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'primary' CHECK (role IN ('primary', 'supporting', 'reference')),
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_data_product_assets_pair
    ON data_product_assets (product_id, asset_id);
CREATE INDEX IF NOT EXISTS idx_data_product_assets_asset_id
    ON data_product_assets (asset_id);
```

### 2.3 Tabel `data_product_queries`
Sample query codes (`usage_examples`) resmi dari manifest listing Snowflake:
```sql
CREATE TABLE IF NOT EXISTS data_product_queries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id UUID NOT NULL REFERENCES data_products(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    sql_text TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT 'snowflake_listing',
    sql_hash TEXT NOT NULL,
    display_order INT NOT NULL DEFAULT 0,
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_data_product_queries_hash
    ON data_product_queries (product_id, source, sql_hash);
```

---

## 3. Kontrak Ingestion (`api/ingestion-schema.json` + Embed Copy)

Pada `$defs.lensadata_snowflake.properties`, tambahkan properti opsional:
- `"marketplace_listings_included": { "type": "boolean" }`
- `"marketplace_listings": { "type": "array", "maxItems": 200, "items": { "$ref": "#/$defs/snowflake_marketplace_listing" } }`

Definisikan `snowflake_marketplace_listing`:
- Wajib: `global_name`, `listing_name`, `title`.
- Opsional: `source_system` (`"snowflake_marketplace" | "snowflake_tag_fallback"`), `subtitle`, `description`, `state`, `distribution`, `owner_name`, `approver_contact`, `support_contact`, `share_name`, `categories[]`, `business_needs[]`, `data_attributes{}`, `target_accounts[]`, `manifest{}`, `visibility`, `published_on`, `source_updated_at`, `member_asset_keys[]` (array FQN 4 segmen lowercase), `usage_examples[]` (`{title, description?, sql_text}`).

Salin identik `api/ingestion-schema.json` → `backend/internal/httpapi/schema/ingestion-schema.json`.

---

## 4. Worker Python (`worker/src/metadata_worker/snowflake_extractor.py`)

### 4.1 Toggle Konfigurasi Baru (`connection_config`)
- `include_marketplace_listings` (default `True`)
- `include_org_usage_listings` (default `True` — auto-fallback bila tidak punya akses org)
- `fallback_tag_data_product` (default **`False`** — hanya nyalakan eksplisit untuk akun single-account trial tanpa Organizational Listings!)

### 4.2 Perbarui `test_connection(cfg)`
Tambahkan capability baru:
- `internal_marketplace_accessible`: probe `SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE` atau `SELECT COUNT(*) FROM INFORMATION_SCHEMA.LISTINGS WHERE 1=0`.

### 4.3 `_extract_marketplace_listings(cur, cfg, service_name, objects, warnings)`
1. Kumpulkan listing dari 3 sumber Snowflake secara defensif (dedupe by `UPPER(global_name)`):
   - **Consumer side (Internal Marketplace):** `SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE` → untuk tiap listing jalankan `DESCRIBE AVAILABLE LISTING <quoted_global_name>`.
   - **Provider side (listing milik akun):** `SHOW LISTINGS` → filter `distribution == 'ORGANIZATION'` (atau `state == 'PUBLISHED'`) → `DESCRIBE LISTING <quoted_name>`.
   - **Information Schema / Org Usage (pengayaan atribut & `published_on`):** `SELECT ... FROM INFORMATION_SCHEMA.LISTINGS` dan (jika `include_org_usage_listings=True`) `SNOWFLAKE.ORGANIZATION_USAGE.LISTINGS`.
   - Setiap query dibungkus `try/except`; jika privilege kurang / fitur belum diaktifkan di akun, catat 1 warning informatif dan lanjutkan!
2. Parse **metadata lengkap listing** (termasuk `manifest` YAML/JSON jika ada di output `DESCRIBE LISTING`):
   - `title`, `subtitle`, `description`, `state`, `distribution`, `owner`, `approver_contact`, `support_contact`, `categories`, `business_needs`, `data_attributes`, `target_accounts`, `usage_examples` (→ `usage_examples[]` berisi `{title, description, sql_text}`!).
   - Tentukan `visibility`: bila `distribution == 'ORGANIZATION'` → `'public'`; bila listing private/terbatas ke akun tertentu atau memiliki label internal → `'internal'` / `'restricted'`.
3. **Resolusi `member_asset_keys[]` dari Share (Provider vs Consumer):**
   - Ambil `share_name` (dan `imported_database` bila consumer listing) dari hasil `DESCRIBE [AVAILABLE] LISTING` / `manifest_yaml`.
   - **Sisi Provider (outbound share):** jalankan `SHOW GRANTS TO SHARE <quoted_share>` untuk mendapatkan objek `TABLE`/`VIEW`/`DYNAMIC TABLE`/`SEMANTIC VIEW` yang di-share.
   - **Sisi Consumer (inbound share dari `SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE`):** `SHOW GRANTS TO SHARE` tidak berlaku untuk inbound share! Gunakan `DESC SHARE <provider_account>.<share_name>` **atau** cocokkan seluruh objek di `objects` yang `database == imported_database` (dari `SHOW SHARES` / `DESCRIBE AVAILABLE LISTING`).
   - Konversi ke FQN 4 segmen lowercase `build_fqn(service_name, db, schema, name)` dan lewati nama tmp via `_is_tmp_name`.
4. **Opsional Tag Fallback (HANYA jika `fallback_tag_data_product=True` DAN hasil listing kosong):**
   - Kelompokkan objek `objects` berdasarkan tag Snowflake `TAG_DATA_PRODUCT` (yang berasal dari `TAG_REFERENCES` Snowflake, **bukan** dbt!).
   - Buat listing virtual dengan `source_system = "snowflake_tag_fallback"`, `global_name = f"tag:{service_name}:{tag_value}".lower()`, `state = "PUBLISHED"`, `visibility = "public"`.
   - Catat warning bahwa data berasal dari fallback `TAG_DATA_PRODUCT` Snowflake karena Organizational Listings kosong/tidak tersedia.
5. **Chunking & Trailing `finalize`:** kirim `marketplace_listings` pada batch tersendiri (`assets: []`, `marketplace_listings_included: true`, `finalize: false`) sebelum trailing `finalize: true` event paling akhir (jaga urutan Fase 4D — dan sertakan `marketplace_listings_included: true` pada trailing `finalize: true` event agar stale marking `MarkStaleDataProductsForService` berjalan tepat sekali setelah semua batch masuk!).
6. Log fase `phase_done(phase="marketplace_listings", count=..., members=..., warnings=...)` dan simpan checkpoint `marketplace_listings.json` (`ckpt.save_json`) + daftarkan di `clear_run()`.

---

## 5. Backend Go

### 5.1 Query `sqlc` (`backend/db/queries/marketplace.sql`)
- `UpsertDataProduct` (ON CONFLICT `global_name DO UPDATE`, reset `deleted_in_source_at = NULL`, set `last_seen_run_id`).
- `MarkStaleDataProductsForService` (`deleted_in_source_at = now()` untuk produk `service_id` dengan `last_seen_run_id <> @run_id` ketika `finalize=true`).
- `UpsertDataProductAsset`, `DeleteStaleDataProductAssets`.
- `UpsertDataProductQuery`, `DeleteStaleDataProductQueries`.
- `ListMarketplaceProducts` + `CountMarketplaceProducts` (BM25 + ILIKE fallback, filter `domain`, `state`, `visibility`, `category`, `dq_status`, `source_system`, `include_stale`, `lim`, `off`).
- `GetMarketplaceProductBySlug` (lookup case-insensitive).
- `ListMarketplaceProductAssets` (join `catalog_assets` — **hanya field aman**, tanpa `ddl`/`meta.dbt.raw_code`).
- `ListMarketplaceProductColumns` (gabungan `catalog_columns` + glossary term + `is_masked` untuk aset anggota).
- `ListMarketplaceProductDqScores` (agregasi `dq_current_score` dari M2 untuk seluruh aset anggota).
- `ListMarketplaceProductSampleQueries` (`data_product_queries` + `asset_sample_queries` dengan `is_public=true` dari M1).
- `ListMarketplaceProductSampleData` (`asset_sample_data` dari M1 untuk aset `primary`, dengan daftar kolom sensitif untuk API-level redaction).

Jalankan `sqlc generate` dari `backend/db`.

### 5.2 Ingestion Service (`backend/internal/catalog/snowflake.go`)
- Ketika `facet.MarketplaceListingsIncluded`:
  - Upsert tiap listing ke `data_products` (slug deterministik snake/kebab lowercase dari `global_name`/`listing_name`).
  - Resolve `member_asset_keys[]` ke `catalog_assets.id` (skip yang belum ada & catat warning), upsert `data_product_assets`, hapus stale member link.
  - Upsert `usage_examples[]` ke `data_product_queries` (`sql_hash = sha256(normalized_sql)`), hapus stale query.
  - Derive `domain_id` otomatis dari domain mayoritas aset anggota (bila ada; tie-breaker alfabetis slug domain agar deterministik). Akses untuk produk `visibility='restricted'` (di M3/M5) merujuk ke `data_products.domain_id` (atau global `catalog:read`).
  - Bila `facet.Finalize == true`, tandai listing lain dari `service_id` yang tidak terlihat pada `run_id` ini sebagai stale (`deleted_in_source_at = now()`).
- Tambahkan counter `MarketplaceListingsUpserted` ke `SnowflakeIngestResult`.

### 5.3 HTTP API (`backend/internal/httpapi/marketplace.go`, `routes.go`, `nuke.go`)
Semua endpoint berada di bawah `authMW.Require` (pada M3 terbuka untuk semua user login termasuk `viewer@`/`norole@`; pada M5 diperketat dengan `marketplace:read`):

1. `GET /api/v1/marketplace/products`
   - Default hanya menampilkan `deleted_in_source_at IS NULL` dan `upper(state) = 'PUBLISHED'`.
   - User tanpa izin catalog hanya melihat `visibility IN ('public', 'internal')`.
   - Return list kartu: `id`, `slug`, `global_name`, `title`, `subtitle`, `state`, `visibility`, `source_system`, `domain_name`, `owner_name`, `categories`, `asset_count`, `dq_overall_score_pct`, `dq_status`, `published_on`, `updated_at`.
2. `GET /api/v1/marketplace/products/{slug}`
   - Tolak `404`/`403` untuk produk `restricted` atau `DRAFT` bila user tidak punya izin catalog.
   - Return DTO **`MarketplaceProductDetail`** berisi **6 komponen lengkap**:
     1. `dq_metrics`: agregasi `dq_current_score` (`overall_score_pct`, `status`, `by_dimension[]`, `by_asset[]`, `computed_at`).
     2. `lineage_summary`: ringkasan node/edge count + daftar relasi antar aset anggota.
     3. `sample_queries[]`: gabungan `usage_examples` dari Snowflake Listing + `asset_sample_queries` (`is_public=true`).
     4. `definition`: `title`, `subtitle`, `description`, `owner_name`, `approver_contact`, `support_contact`, `categories`, `business_needs`, `data_attributes`, `published_on`.
     5. `dictionary[]`: daftar aset anggota → kolom (`name`, `data_type`, `description`, `is_primary_key`, `is_masked`, `glossary_terms[]`).
     6. `assets[]`: metadata aman (`id`, `fqn`, `name`, `asset_type`, `domain_name`, `role`, `row_count`, `description`, `dq_score_pct`, `dq_status`).
   - **Larangan keras:** DTO **tidak boleh** mengandung `ddl`, `raw_code`, `compiled_code`, `grants`, atau `meta.snowflake.security` detail internal.
3. `GET /api/v1/marketplace/products/{slug}/lineage`
   - Return graf lineage (`nodes[]`, `edges[]`, `column_edges[]`) yang sudah difilter aman (hanya aset anggota + konteks 1-hop aman, tanpa field sensitif).
4. `GET /api/v1/marketplace/products/{slug}/sample-data`
   - Return preview baris contoh per aset `primary` dari `asset_sample_data` dengan **API-level redaction wajib** untuk seluruh kolom `is_masked`, `pii.sensitive`, atau `sensitivity.restricted`.
5. Perbarui `nuke.go` (`data_product_queries`, `data_product_assets`, `data_products`).
6. Perbarui `api/openapi.yaml` + jalankan `cd frontend && npm run generate:api`.

---

## 6. Frontend React (`frontend/src/`)

1. **`frontend/src/api/client.ts`:** tambah `marketplaceProducts`, `marketplaceProductDetail`, `marketplaceProductLineage`, `marketplaceProductSampleData`.
2. **Routes (`frontend/src/App.tsx`):**
   - `/marketplace` → `MarketplacePage`
   - `/marketplace/:slug` → `MarketplaceDetailPage`
   - `/marketplace/:slug/:tab` → `MarketplaceDetailPage`
3. **Sidebar (`frontend/src/components/layout.tsx`):** tampilkan menu **Marketplace** (ikon `Store` / `ShoppingBag`) untuk **semua user login**.
4. **Halaman `/marketplace` (`frontend/src/pages/marketplace.tsx`):**
   - Read-only curated storefront (tanpa tombol `+ Create Product` — tampilkan subtitle kecil *"Synced from Snowflake Internal Marketplace"* + timestamp sync terakhir).
   - Search bar (`Cmd/Ctrl+K` ready), facet filter (`SelectMenu`): Domain, Category, DQ Status, Visibility/Source.
   - Grid/List toggle: kartu produk menampilkan Title, Subtitle, Domain badge, DQ Score badge, `N assets`, Categories, Owner, `Published on`, badge sumber (`Snowflake Marketplace` / `Tag Fallback`).
   - Empty state informatif jika belum ada Organizational Listing yang di-ingest dari Snowflake (menjelaskan cara mengaktifkan di `Settings → Ingestion` dan syarat privilege Snowflake).
5. **Halaman `/marketplace/:slug` (`frontend/src/pages/marketplace-detail.tsx`):**
   - Header: Title, Subtitle, Domain, Owner/Support/Approver Contact, DQ Overall Score pill, badge `Source: Snowflake Listing`, dan tombol **"Open in Catalog"** (hanya muncul bila user punya `metadata:read` — di M5 diganti `catalog:read`).
   - 7 tab:
     1. **`Overview`** — definisi/markdown tersanitasi (anti-XSS), `business_needs`, `data_attributes`, ringkasan KPI DQ & jumlah aset.
     2. **`Assets`** — daftar aset anggota (`primary`/`supporting`/`reference`), tipe, deskripsi, skor DQ.
     3. **`Data Dictionary`** — tabel kolom terkelompok per aset anggota (search kolom, tipe, deskripsi, PK, `Masked`, glossary chips).
     4. **`Sample Queries`** — `usage_examples` resmi listing + query `is_public`, tombol `Copy SQL`.
     5. **`Sample Data`** — preview baris contoh per aset `primary` dengan indikator `Redacted` untuk kolom sensitif.
     6. **`DQ Metrics`** — skor `overall` & breakdown per dimensi (`dq_current_score`) + per aset anggota.
     7. **`Lineage`** — graf `LineageFlowExplorer` dengan prop baru **`consumerMode={!canAccessCatalog}`**: dalam mode konsumen, klik node hanya membuka panel detail aman (tanpa field DDL/grants) dan **menyembunyikan/menonaktifkan tautan "Open in Data Catalog"** agar Business User tidak diarahkan ke `/table/:fqn/schema` (`403`).
6. **Command Palette (`frontend/src/components/command-palette.tsx`):** tambahkan hasil pencarian Data Products → `/marketplace/:slug`.
7. **`frontend/src/components/ingestion/service-editor-drawer.tsx`:** tambahkan toggle `include_marketplace_listings` (default `true`), `include_org_usage_listings` (default `true`), `fallback_tag_data_product` (default `false`, dengan keterangan jelas), dan capability row `internal_marketplace_accessible` (`INTERNAL MARKETPLACE`).

---

## 7. Pengujian & Verifikasi (Wajib Lulus)

1. **Worker (`pytest` di Docker):**
   - Parsing `SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE` + `DESCRIBE AVAILABLE LISTING` + `manifest` (`usage_examples`, `categories`, `data_attributes`).
   - Resolusi member objects via `SHOW GRANTS TO SHARE`.
   - Graceful warning bila `SHOW AVAILABLE LISTINGS` / `ORGANIZATION_USAGE` ditolak privilege.
   - `fallback_tag_data_product=False` tidak menghasilkan listing dari tag; `True` menghasilkan listing `source_system='snowflake_tag_fallback'` hanya dari tag Snowflake.
   - Validasi payload terhadap `api/ingestion-schema.json`.
2. **Backend (`go vet ./... && go test -count=1 ./...` di Docker):**
   - Tambah `backend/internal/integration/m3_marketplace_test.go`:
     - Ingest listing Snowflake → `data_products`, `data_product_assets`, `data_product_queries` terisi & idempotent.
     - Re-ingest dengan `finalize=true` tanpa 1 listing → listing lama bertanda `deleted_in_source_at`.
     - Pastikan **tidak ada** endpoint `POST/PATCH/DELETE /api/v1/data-products` (404/405).
     - User tanpa role (`norole@`) dan `viewer@` bisa membuka `GET /marketplace/products` dan detail produk `published`/`public` dengan 6 komponen lengkap.
     - Produk `DRAFT` / `restricted` tidak tampil / `403` untuk `norole@`/`viewer@`.
     - Verifikasi JSON response `MarketplaceProductDetail` **tidak** mengandung key `ddl`, `raw_code`, `compiled_code`, atau `grants`.
     - Redaction PII aktif pada `GET /marketplace/products/{slug}/sample-data`.
   - Verifikasi `TestNukeAssetsTx_Rollback` mencakup `data_products`, `data_product_assets`, `data_product_queries`.
3. **Frontend (`npm run lint && npx tsc --noEmit && npm run build` di Docker):**
   - 0 error lint, 0 `<select` native baru, build sukses.

---

## 8. Checklist DoD

- [ ] Migrasi `00024_data_products_marketplace.sql` berjalan bersih (up/down).
- [ ] Marketplace 100% bersumber dari ingestion Snowflake Internal Marketplace (tanpa manual CRUD produk dan tanpa auto-product dari dbt).
- [ ] `sqlc generate`, dual `ingestion-schema.json`, `openapi.yaml` + `schema.d.ts`, `nuke.go` sinkron.
- [ ] DTO aman terpisah, render markdown bebas `dangerouslySetInnerHTML`, `consumerMode` pada `LineageFlowExplorer`, & redaction PII (`manual` + `propagated`) terverifikasi lewat test otomatis.
- [ ] Semua test worker, backend, dan frontend lulus di Docker.
- [ ] UI `/marketplace` dan `/marketplace/:slug/*` terverifikasi visual (light & dark mode).
- [ ] Perbarui status M3 di `AMMAN_REQUIREMENTS/requirements.md` dan catat di `MEMORY.md`.
