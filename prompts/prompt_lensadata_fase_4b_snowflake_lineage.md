# Prompt Eksekusi — LensaData Fase 4B: Snowflake Lineage (DDL `sqlglot` + `OBJECT_DEPENDENCIES` + Optional `QUERY_HISTORY`)

> **Konteks:** Pada Fase 4A, konektor Snowflake (`worker/src/metadata_worker/snowflake_extractor.py`) sudah berhasil meng-ingest metadata objek (`TABLES`/`COLUMNS`, `DYNAMIC TABLES`, `PRIMARY`/`IMPORTED KEYS`, `GET_DDL`, `TAG_REFERENCES`), namun **belum mengekstrak lineage** (`edges` / `column_edges`). Akibatnya, objek khusus Snowflake seperti `amman_snowflake.dev_ent_amman_data.sch_gold.dt_fuel_efficiency_by_truck` tampil sebagai node terisolasi di tab Lineage LensaData padahal di Snowsight memiliki 2 upstream (`TBL_DP_F_FUEL_VOLUME`, `TBL_DP_F_OPERATION_HAUL`) dan 2 downstream (`VW_SEC_EXECUTIVE_SUMMARY`, `VW_TRUCK_360`).

> **Target Fase 4B:** Mengisi `lineage_edges` dan `lineage_column_edges` dari Snowflake secara **non-destruktif** dan **idempoten**, menggunakan kombinasi:
> 1. **DDL Parsing via `sqlglot`** (`edge_source = 'snowflake_ddl'`) — instan, tanpa latency, menghasilkan *table-level* + *column-level* lineage untuk View, Materialized View, dan Dynamic Table.
> 2. **`SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES`** (`edge_source = 'snowflake_dependency'`) — sumber resmi tab *Lineage* Snowsight; menangkap dependensi objek termasuk **Secure View** (`VW_SEC_EXECUTIVE_SUMMARY`) yang gagal `GET_DDL` pada role `RL_INGESTION_LENSADATA`.
> 3. **Optional Query History Lineage** (`edge_source = 'query_history'`) — mengaktifkan toggle ekstraksi `SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY` (reusing `query_history_parser.py` & `IngestQueriesBatch` yang sudah ada dari Fase 3) untuk melacak `CTAS`/`INSERT`/`MERGE` antar base table.

---

## 1. Aturan Wajib & Konvensi Repo (Jangan Dilanggar)

- **FQN harus 4 segmen full lowercase:** `<service_name>.<database>.<schema>.<name>` (contoh: `amman_snowflake.dev_ent_amman_data.sch_gold.dt_fuel_efficiency_by_truck`).
- **Nama kolom di `lineage_column_edges` dinormalisasi ke lowercase** agar cocok dengan `catalog_columns` hasil Fase 4A (yang sudah lowercased oleh migration `00013`).
- **Kontrak schema sinkron 2 tempat:** setiap perubahan pada `api/ingestion-schema.json` **WAJIB** disalin identik ke `backend/internal/httpapi/schema/ingestion-schema.json` (untuk `//go:embed`).
- **OpenAPI tunggal:** ubah `api/openapi.yaml` bila menambah field API, lalu jalankan `npm run generate:api` di `frontend/`.
- **sqlc:** setiap perubahan SQL di `backend/db/queries/*.sql` diikuti `sqlc generate` dari folder `backend/db`.
- **Non-destructive:** jangan hapus `edge_source = 'dbt'` atau `'manual'` saat ingest Snowflake. Reconcile PII (`ReconcileForEdges`) **wajib** dipanggil dalam transaksi yang sama setelah edge baru masuk.
- **Jangan pakai `<select>` native di frontend**; gunakan `SelectMenu` / komponen di `frontend/src/components/ui/pickers.tsx`.
- **Tidak ada secret plaintext di DB/log/API** — koneksi Snowflake tetap membaca kredensial dari env var (`SNOWFLAKE_*`).
- **Docker host Windows:** `make` tidak tersedia; gunakan perintah `docker compose -f deploy/docker-compose.yaml --env-file .env ...`. Jika `api` di-recreate, jalankan `docker compose -f deploy/docker-compose.yaml restart frontend` karena Nginx meng-cache IP container API.

---

## 2. Perubahan Kontrak (`api/ingestion-schema.json` + embed copy)

Tambahkan properti opsional pada `$defs.lensadata_snowflake`:

- `edges[]` (array, default `[]`):
  ```json
  {
    "source_asset_key": "amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_f_operation_haul",
    "target_asset_key": "amman_snowflake.dev_ent_amman_data.sch_gold.dt_fuel_efficiency_by_truck",
    "edge_source": "snowflake_ddl"
  }
  ```
  - `edge_source` enum: `["snowflake_ddl", "snowflake_dependency"]`
  - `source_asset_key` dan `target_asset_key` harus match pattern 4 segmen lowercase `^[a-z0-9_$-]+(\.[a-z0-9_$-]+){3}$`.
- `column_edges[]` (array, default `[]`):
  ```json
  {
    "source_asset_key": "...",
    "source_column": "truck_name",
    "target_asset_key": "...",
    "target_column": "truck_name",
    "transform": "Direct",
    "edge_source": "snowflake_ddl"
  }
  ```
  - `transform` enum: `["Direct", "Derived", "SQL"]` (sama seperti `dbt_column_edge`).
  - `edge_source` enum: `["snowflake_ddl"]` (default `"snowflake_ddl"`).

Salin persis `api/ingestion-schema.json` → `backend/internal/httpapi/schema/ingestion-schema.json`.

---

## 3. Worker Python (`worker/src/metadata_worker/`)

### 3.1 `snowflake_extractor.py` — Ekstraksi DDL Lineage (`sqlglot`)
Reuse helper yang sudah ada di `worker/src/metadata_worker/sql_lineage.py` (`extract_table_edges`, `extract_column_edges`) dengan `dialect="snowflake"`.

Untuk setiap asset yang punya `ddl` (tidak kosong) dan `table_type` termasuk `VIEW`, `MATERIALIZED VIEW`, `DYNAMIC TABLE`:
1. Normalisasi pernyataan DDL agar `sqlglot` bisa mem-parse bagian `SELECT`/`WITH`-nya dengan bersih:
   - Buang header sebelum kata kunci `AS\s+(WITH|SELECT)\b` (regex case-insensitive, multiline), misalnya `CREATE OR REPLACE DYNAMIC TABLE ... TARGET_LAG = ... AS`, `CREATE OR REPLACE MATERIALIZED VIEW ... AS`, `CREATE OR REPLACE VIEW ... AS`.
   - Jika setelah stripping masih tidak ada `SELECT`/`WITH`, lewati tanpa error dan tambahkan ke `warnings` hanya bila gagal tak terduga.
2. Buat resolver `resolve_base(table_ref)` yang memetakan:
   - `catalog.db.table` → `f"{service_name}.{catalog}.{db}.{table}".lower()`
   - `db.table` (tanpa catalog) → `f"{service_name}.{asset_database}.{db}.{table}".lower()`
   - `table` (tanpa db/catalog) → `f"{service_name}.{asset_database}.{asset_schema}.{table}".lower()`
   - Pastikan **lowercase penuh** dan abaikan self-edge (`source_asset_key == target_asset_key`).
3. Ekstrak **table-level edges**:
   - Panggil `extract_table_edges(select_sql, self_asset_key, resolve_base, dialect="snowflake")`.
   - Emit ke `edges[]` dengan `edge_source = "snowflake_ddl"`.
4. Ekstrak **column-level edges**:
   - Panggil `extract_column_edges(select_sql, self_asset_key, resolve_base, dialect="snowflake")`.
   - Normalisasi `source_column` dan `target_column` ke `.lower()`.
   - Emit ke `column_edges[]` dengan `edge_source = "snowflake_ddl"`.
   - Catatan: kegagalan parse `sqlglot` **tidak boleh** menggagalkan ingestion; tangkap exception, log warning, lanjutkan objek berikutnya.

### 3.2 `snowflake_extractor.py` — Ekstraksi `SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES`
Tambahkan fungsi `extract_object_dependencies(conn, service_name, include_databases, warnings)`:
1. Jalankan query (dengan timeout aman dan `try/except` jika role tidak punya akses atau view kosong):
   ```sql
   SELECT
       REFERENCED_DATABASE,
       REFERENCED_SCHEMA,
       REFERENCED_OBJECT_NAME,
       REFERENCED_OBJECT_DOMAIN,
       REFERENCING_DATABASE,
       REFERENCING_SCHEMA,
       REFERENCING_OBJECT_NAME,
       REFERENCING_OBJECT_DOMAIN
   FROM SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES
   WHERE (
       UPPER(REFERENCED_DATABASE) IN (%s)
       OR UPPER(REFERENCING_DATABASE) IN (%s)
   )
   AND REFERENCED_OBJECT_DOMAIN IN ('TABLE', 'VIEW', 'DYNAMIC TABLE', 'MATERIALIZED VIEW')
   AND REFERENCING_OBJECT_DOMAIN IN ('TABLE', 'VIEW', 'DYNAMIC TABLE', 'MATERIALIZED VIEW')
   ```
   - Gunakan parameterized binding untuk daftar `include_databases` (case-insensitive uppercase).
   - Catatan: jika `OBJECT_DEPENDENCIES` error karena izin/edition, tambahkan satu string informatif ke `warnings[]` dan lanjutkan tanpa fail.
2. Untuk setiap baris:
   - `source_asset_key = f"{service_name}.{ref_db}.{ref_schema}.{ref_name}".lower()`
   - `target_asset_key = f"{service_name}.{ring_db}.{ring_schema}.{ring_name}".lower()`
   - Lewati jika salah satu kosong atau `source_asset_key == target_asset_key`.
   - Emit ke `edges[]` dengan `edge_source = "snowflake_dependency"`.
3. Deduplikasi `(source_asset_key, target_asset_key, edge_source)` sebelum dimasukkan ke batch payload.

### 3.3 Chunking & Payload (`build_snowflake_events`)
- Ikuti pola `dbt_parser.build_events` yang sudah terbukti di Fase 3.7 (batas aman `< 750 KB` per event agar selalu di bawah limit 1 MiB API):
  - Masukkan `edges[]` dan `column_edges[]` milik suatu `target_asset_key` ke chunk asset yang sama jika muat.
  - Jika suatu chunk melebihi `chunk_bytes`, pecah sisa `edges` / `column_edges` ke event metadata-only (`assets: []`, `run_id` sama, `is_final: true` hanya di event paling akhir).
- **Wajib kirim array `[]`, jangan `null`** untuk `edges` dan `column_edges`.

### 3.4 Optional: Flag `extract_query_history` di `connection_config`
- Bila `connection_config.get("include_query_history")` bernilai `True`:
  - Ambil query `CREATE TABLE ... AS SELECT`, `INSERT INTO ...`, `MERGE INTO ...` yang sukses dalam rentang `query_history_lookback_hours` (default `24`) dari `SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY` (filter `EXECUTION_STATUS = 'SUCCESS'`, `QUERY_TYPE IN ('CREATE_TABLE_AS_SELECT', 'INSERT', 'MERGE')`, exclude `SERVICE_NAME` / `SYSTEM` metadata queries).
  - Parsing via `query_history_parser.py` yang sudah ada (dengan `service_name` prefix 4 segmen lowercase) dan kirim sebagai event `metadata.lensadata_queries` menggunakan endpoint ingestion yang sama (`edge_source = 'query_history'`).
  - Default `include_query_history = False` di Fase 4B agar run Snowflake default tetap cepat dan hemat kredit warehouse.

### 3.5 `test_connection` (`snowflake_extractor.py`)
Tambahkan probe capability opsional `object_dependencies: bool` (execute `SELECT 1 FROM SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES LIMIT 1` dalam `try/except`) sehingga UI Settings > Ingestion menampilkan apakah akun/role mendukung lineage dependensi resmi Snowflake.

---

## 4. Backend Go (`backend/`)

### 4.1 `backend/internal/catalog/snowflake.go`
1. Perluas struct `SnowflakeFacet`:
   ```go
   Edges       []SnowflakeEdge       `json:"edges"`
   ColumnEdges []SnowflakeColumnEdge `json:"column_edges"`
   ```
   dengan:
   ```go
   type SnowflakeEdge struct {
       SourceAssetKey string `json:"source_asset_key"`
       TargetAssetKey string `json:"target_asset_key"`
       EdgeSource     string `json:"edge_source"`
   }
   type SnowflakeColumnEdge struct {
       SourceAssetKey string `json:"source_asset_key"`
       SourceColumn   string `json:"source_column"`
       TargetAssetKey string `json:"target_asset_key"`
       TargetColumn   string `json:"target_column"`
       Transform      string `json:"transform"`
       EdgeSource     string `json:"edge_source"`
   }
   ```
2. Di `IngestSnowflakeBatch(ctx, tx, ...)`:
   - Setelah loop upsert `assets`, proses `facet.Edges`:
     - Normalisasi `source_asset_key`, `target_asset_key` ke `strings.ToLower`.
     - Validasi `edge_source` ∈ `{snowflake_ddl, snowflake_dependency}` (fallback `snowflake_ddl` jika kosong).
     - Lookup `sourceID` / `targetID` via `GetCatalogAssetIDByKey` (case-insensitive). Jika upstream/downstream belum ada di `catalog_assets` (mis. referensi ke DB/schema lain di luar scope), buat stub menggunakan `UpsertSnowflakeStubAsset` (`source_origin=['snowflake']`, `meta={"stub":true}`, domain `default`).
     - Insert ke `lineage_edges` menggunakan `ON CONFLICT (source_asset_id, target_asset_id, edge_source) DO NOTHING`.
     - Catat `edgesUpserted` dan akumulasi `targetID` untuk `ReconcileForEdges`.
   - Proses `facet.ColumnEdges`:
     - Normalisasi key dan kolom ke lowercase.
     - Insert ke `lineage_column_edges` (`edge_source='snowflake_ddl'`, `transform`) **hanya jika** kedua aset (`sourceID` dan `targetID`) sudah terdaftar dan bukan stub (sama seperti aturan dbt di `ingest.go`).
     - Catat `columnEdgesUpserted`.
   - Panggil `ReconcileForEdges(ctx, tx, targetIDs)` (dari `internal/catalog/propagation.go`) agar klasifikasi PII/sensitivitas ikut terpropagasi lewat edge Snowflake baru!
   - Akumulasikan `edges_upserted` dan `column_edges_upserted` ke `ingestion_runs` (idempoten per `batch_index`, mengikuti pola `assets_upserted`).
   - Return `edgesUpserted` dan `columnEdgesUpserted` ke `audit.go` → respons API `202` (`ingestion.go`).

### 4.2 Verifikasi Query `backend/db/queries/catalog.sql`
Periksa query graph di `catalog.sql` / `catalog.go` (`ListLineageEdgesAmongAssets`, `ListLineageColumnEdgesInGraph`, recursive upstream/downstream):
- Pastikan **tidak** memfilter `edge_source = 'dbt'` saja — semua `edge_source` (`dbt`, `query_history`, `snowflake_ddl`, `snowflake_dependency`) harus ikut ditarik!
- Jika ada edge ganda antara pasangan `(source_asset_id, target_asset_id)` dari `snowflake_ddl` dan `snowflake_dependency` (atau `dbt`), pastikan dedupe di level graph builder / UI agar tidak tampil garis dobel. (Prioritas label tampilan: `dbt` > `snowflake_ddl` > `snowflake_dependency` > `query_history`.)

---

## 5. Frontend (`frontend/`)

1. **`src/lib/badges.ts`**: Tambahkan helper warna/label singkat untuk `edge_source`:
   - `dbt` → `dbt` (sky)
   - `snowflake_ddl` → `Snowflake DDL` (cyan/blue)
   - `snowflake_dependency` → `Snowflake Dep` (indigo)
   - `query_history` → `Query History` (amber)
2. **`src/components/lineage-flow.tsx`**:
   - Tampilkan sumber edge (`edge_source`) secara halus di tooltip/label edge saat hover atau klik (tanpa mengganggu kerapian graph).
   - Pastikan tidak ada garis dobel jika satu pasangan node memiliki beberapa `edge_source`.
3. **`src/pages/ingestion.tsx`**:
   - Pada modal Add/Edit Service Snowflake, tampilkan badge capability `OBJECT_DEPENDENCIES` hasil *Test Connection*.
   - Tambahkan toggle opsional **"Include Query History Lineage (24h)"** (`include_query_history`, default OFF) di konfigurasi Snowflake.
   - Pada tab **Runs**, pastikan kolom `Edges` ikut menampilkan jumlah edge Snowflake yang berhasil di-ingest.

---

## 6. Automated Tests yang Wajib Ditambahkan / Lulus

### Worker (`worker/tests/test_snowflake_extractor.py`)
1. `test_extract_ddl_lineage_dynamic_table`: parse DDL `DT_FUEL_EFFICIENCY_BY_TRUCK` → menghasilkan:
   - table edges: `tbl_dp_f_operation_haul -> dt_fuel_efficiency_by_truck` dan `tbl_dp_f_fuel_volume -> dt_fuel_efficiency_by_truck` (`edge_source='snowflake_ddl'`).
   - column edges ter-lowercase (mis. `truck_name -> truck_name`, `tons -> total_tonnes`).
2. `test_extract_ddl_lineage_view_and_materialized_view`: parse DDL `VW_TRUCK_360` & `MV_FLEET_STATUS_CURRENT`.
3. `test_extract_ddl_lineage_invalid_sql_non_fatal`: DDL rusak tidak crash, hanya masuk `warnings`.
4. `test_extract_object_dependencies_secure_view`: mock hasil `OBJECT_DEPENDENCIES` → menghasilkan edge ke `vw_sec_executive_summary` dengan `edge_source='snowflake_dependency'`.
5. `test_build_snowflake_events_chunks_large_edges`: event tetap `< 1 MiB`, `edges` dan `column_edges` selalu list `[]` (bukan `null`), `is_final=true` hanya di batch terakhir.

### Backend (`backend/internal/integration/fase4a_test.go` atau `fase4b_snowflake_lineage_test.go`)
1. `TestFase4B_SnowflakeLineageEdgesAndColumnEdges`: ingest batch Snowflake dengan `edges` (`snowflake_ddl` + `snowflake_dependency`) dan `column_edges` → verify idempotent 2× run, `GET /catalog/assets/by-fqn/{fqn}` mengembalikan `graph` dengan upstream, downstream, dan `column_edges`.
2. `TestFase4B_SnowflakeLineageNonDestructiveWithDbt`: asset yang sudah punya edge `dbt` tetap mempertahankan edge `dbt` setelah ingest Snowflake.
3. `TestFase4B_SnowflakeLineagePiiPropagation`: tag/klasifikasi PII manual di upstream terpropagasi ke downstream Dynamic Table melalui `ReconcileForEdges`.

---

## 7. Urutan Verifikasi & Smoke Test Live

1. Sync schema: `cp api/ingestion-schema.json backend/internal/httpapi/schema/ingestion-schema.json`.
2. Jika ada perubahan SQL: `cd backend/db && sqlc generate`.
3. Worker tests:
   ```bash
   docker build -f worker/Dockerfile --target test -t lensadata-worker-test .
   docker run --rm lensadata-worker-test
   ```
4. Backend tests:
   ```bash
   docker build -f backend/Dockerfile --target test -t lensadata-backend-test ./backend
   docker run --rm --network lensadata_default \
     -e DATABASE_URL="postgres://lensadata:change-me-lensadata-db-password@postgres:5432/lensadata?sslmode=disable" \
     -e SESSION_SECRET=test-session-secret-0123456789abcdef \
     -e INGESTION_SERVICE_TOKEN=test-service-token \
     lensadata-backend-test sh -c "go vet ./... && go test -count=1 ./..."
   ```
5. Frontend checks:
   ```bash
   docker build -f frontend/Dockerfile --target builder -t lensadata-frontend-test ./frontend
   docker run --rm lensadata-frontend-test sh -c "npm run lint && npx tsc --noEmit && npm run build"
   ```
6. Rebuild & restart stack:
   ```bash
   docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build api job-worker ingestion-worker frontend
   docker compose -f deploy/docker-compose.yaml restart frontend
   ```
7. **Live Smoke Test di LensaData:**
   - Buka **Settings → Ingestion → Services → `amman_snowflake` → Run Now**.
   - Pastikan status run `completed` dengan `edges_upserted > 0`.
   - Buka `/table/amman_snowflake.dev_ent_amman_data.sch_gold.dt_fuel_efficiency_by_truck/lineage`.
   - **Kriteria Lulus:**
     - Upstream tampil: `tbl_dp_f_fuel_volume`, `tbl_dp_f_operation_haul`.
     - Downstream tampil: `vw_truck_360` (dan `vw_sec_executive_summary` jika `OBJECT_DEPENDENCIES` sudah terisi di akun trial).
     - Toggle **Column lineage** menampilkan relasi kolom dari DDL `sqlglot`.
     - Angka `Downstream assets` dan `Max depth` di kartu ringkasan atas tidak lagi `0`.
