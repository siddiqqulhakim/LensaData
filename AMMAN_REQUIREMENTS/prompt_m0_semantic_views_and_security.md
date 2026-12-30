# Prompt Eksekusi — LensaData Milestone 0: Semantic View, Security Information & Policy Applied

> **Dokumen acuan:** `AMMAN_REQUIREMENTS/requirements.md` (§3 — Milestone 0).
> **Menutup kebutuhan:** **#4 (penuh)**, **#5 (parsial: Security Info & Policy Applied)**, dan **#7 (parsial: lineage `SEMANTIC VIEW` & penanganan `SECURE VIEW`)**.
>
> **Konteks:** Saat ini LensaData (sampai migrasi `00020_lineage_history_watermarks.sql`, Fase 4D–4F) sudah mendukung stateful async ingestion Snowflake (`2h` timeout + checkpoint di `worker/src/metadata_worker/snowflake_checkpoint.py`) untuk `BASE TABLE`, `VIEW`, `MATERIALIZED VIEW`, `DYNAMIC TABLE`, `PRIMARY`/`IMPORTED KEYS`, `GET_DDL`, `TAG_REFERENCES`, serta lineage lengkap (`snowflake_ddl`, `snowflake_dependency` via `OBJECT_DEPENDENCIES`, `snowflake_get_lineage` via `SNOWFLAKE.CORE.GET_LINEAGE`, `query_history`, dan `snowflake_access_history` via `ACCESS_HISTORY` + watermarks).
> **Yang belum ada:**
> 1. Objek **`SEMANTIC VIEW`** (ekstraksi, struktur dimensi/fakta/metric/logical tables/relationships, lineage ke tabel sumber, tipe aset & tampilan UI).
> 2. **Security Information** (`TABLE_OWNER` / Snowflake owner role — sudah ditarik ke `obj["owner"]` namun belum punya kolom terstruktur di DB, `is_secure` flag termasuk `SECURE VIEW`, dan `GRANTS` / privileges role).
> 3. **Policy Applied** (`MASKING_POLICY`, `ROW_ACCESS_POLICY`, `AGGREGATION_POLICY`, `PROJECTION_POLICY`, `PRIVACY_POLICY`, termasuk tag-based policy dari `POLICY_REFERENCES` beserta flag kolom `is_masked`).
> 4. Penanganan rapi **`SECURE VIEW`** ketika `GET_DDL` dibatasi oleh Snowflake privilege (contoh nyata di `DEV_ENT_AMMAN_DATA`: `VW_SEC_EXECUTIVE_SUMMARY`).
>
> **Catatan Auth & RBAC:** Milestone ini tetap memakai **dev-mode login + RBAC existing** (`metadata:read` / `metadata:write` / `admin:manage`). Jangan mengimplementasikan OIDC/SSO (M4) atau segregasi `marketplace:read`/`catalog:read` (M5) di milestone ini.

---

## 1. Aturan Wajib & Konvensi Repo (Jangan Dilanggar)

1. **FQN 4 segmen full lowercase:** `<service_name>.<database>.<schema>.<name>` (contoh: `amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_operator_employee`).
2. **Nama kolom lowercase penuh** di `catalog_columns`, `asset_policies.ref_column_name`, dan `lineage_column_edges` agar selalu cocok dengan hasil normalisasi migrasi `00013`.
3. **Zero Data Loss Merge Contract (dbt × Snowflake):**
   - **Jangan pernah** menimpa atau menghapus data milik dbt (`quality_assertions`, `meta.dbt`, `edge_source='dbt'`, `description` dbt non-empty, `manual_overrides`).
   - Snowflake adalah pemilik `is_secure`, `snowflake_owner_role`, `asset_policies`, `asset_grants`, `catalog_columns.is_masked`, `meta.snowflake.semantic_view`, dan `edge_source='snowflake_semantic_view'`.
4. **Kontrak schema sinkron 2 tempat:** setiap perubahan pada `api/ingestion-schema.json` **WAJIB** disalin identik ke `backend/internal/httpapi/schema/ingestion-schema.json` (`//go:embed`).
5. **OpenAPI sumber kebenaran tunggal:** ubah `api/openapi.yaml` untuk setiap perubahan endpoint/DTO, lalu jalankan `npm run generate:api` di `frontend/` untuk memperbarui `frontend/src/api/schema.d.ts`.
6. **sqlc:** setiap perubahan query di `backend/db/queries/*.sql` diikuti `sqlc generate` dari folder `backend/db`. Gunakan explicit type cast (`@param::text`, `@param::jsonb`, `@param::boolean`, `@param::text[]`) bila diperlukan agar sqlc tidak menghasilkan `interface{}`. Hindari nama argumen `limit`/`offset` (pakai `lim`/`off`).
7. **Kredensial terenkripsi:** jangan tambahkan env var secret baru; konektor Snowflake sudah membaca kredensial hasil dekripsi AES-256-GCM dari `services.secrets_enc`. Jangan pernah log password/private key/isi definisi sensitif.
8. **Frontend UI:**
   - **Jangan gunakan `<select>` native** — gunakan `SelectMenu` / komponen di `frontend/src/components/ui/pickers.tsx`.
   - Ikuti pola warna pastel + dark mode di `frontend/src/lib/badges.ts`.
9. **Nuke Assets:** tambahkan semua tabel baru (`asset_policies`, `asset_grants`) ke `NukeAssetsTx` di `backend/internal/httpapi/nuke.go` dan verifikasi di `backend/internal/integration/nuke_test.go`.
10. **Stateful Checkpoint & Progress (Fase 4D):** `SnowflakeIngestWorker` berjalan async `202` + polling (`/internal/ingest-status/{run_id}`, `SNOWFLAKE_JOB_TIMEOUT` default `2h`). Daftarkan fase baru (`semantic_views`, `policies`, `grants`) di `_run_ingest_snowflake_stateful` (`worker/src/metadata_worker/snowflake_extractor.py`) menggunakan `_mark(phase, **info)` & checkpoint `objects.json` (`worker/src/metadata_worker/snowflake_checkpoint.py`), dan jaga agar `clear_run()` ikut membersihkan file cache tambahan (jika ada) serta trailing `finalize: true` event tetap dikirim paling akhir setelah `query_history`/`access_history`.
11. **Tmp Filtering (Fase 4E):** Gunakan helper `_is_tmp_name` (`worker/src/metadata_worker/query_history_parser.py`) saat memproses `SEMANTIC VIEW`, `POLICY_REFERENCES`, dan `GRANTS_TO_ROLES` agar objek `__dbt_tmp`/`_tmp` tidak bocor ke katalog.
12. **Windows host:** `make` tidak tersedia. Jalankan semua build/test via `docker compose -f deploy/docker-compose.yaml --env-file .env ...` dan `docker build`/`docker run`. Setelah `docker compose up -d --force-recreate api`, wajib `docker compose -f deploy/docker-compose.yaml restart frontend` agar Nginx tidak meng-cache IP lama container API (502).
13. **Idempotent & graceful degradation:** jika role Snowflake tidak punya akses ke `SHOW SEMANTIC VIEWS`, `POLICY_REFERENCES`, atau `GRANTS_TO_ROLES`, catat **warning terstruktur** dan lanjutkan run — **jangan** gagalkan seluruh ingestion.

---

## 2. Desain Database — Migrasi `00021_semantic_views_and_security.sql`

Buat file `backend/db/migrations/00021_semantic_views_and_security.sql` (idempotent dengan `IF NOT EXISTS`). Catatan: migrasi existing sudah sampai `00020_lineage_history_watermarks.sql`; `catalog_assets.asset_type` bertipe `TEXT NOT NULL` tanpa `CHECK` constraint, jadi nilai `'semantic_view'` bisa langsung dipakai tanpa mengubah constraint.

### 2.1 Tabel `asset_policies`
Menyimpan seluruh policy Snowflake yang diterapkan ke suatu aset (baik level tabel maupun level kolom, baik direct maupun tag-based):

```sql
CREATE TABLE IF NOT EXISTS asset_policies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    policy_name TEXT NOT NULL,
    policy_db TEXT NOT NULL DEFAULT '',
    policy_schema TEXT NOT NULL DEFAULT '',
    policy_fqn TEXT NOT NULL,
    policy_kind TEXT NOT NULL,
    ref_column_name TEXT NULL,
    ref_arg_column_names TEXT[] NOT NULL DEFAULT '{}',
    tag_db TEXT NULL,
    tag_schema TEXT NULL,
    tag_name TEXT NULL,
    tag_value TEXT NULL,
    policy_status TEXT NOT NULL DEFAULT 'ACTIVE',
    body_excerpt TEXT NULL,
    source TEXT NOT NULL DEFAULT 'snowflake',
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_policies_key
    ON asset_policies (asset_id, lower(policy_fqn), upper(policy_kind), COALESCE(lower(ref_column_name), ''));
CREATE INDEX IF NOT EXISTS idx_asset_policies_asset_id ON asset_policies (asset_id);
CREATE INDEX IF NOT EXISTS idx_asset_policies_kind ON asset_policies (upper(policy_kind));
CREATE INDEX IF NOT EXISTS idx_asset_policies_fqn ON asset_policies (lower(policy_fqn));
```

Nilai standar `policy_kind` (uppercase):
`MASKING_POLICY`, `ROW_ACCESS_POLICY`, `AGGREGATION_POLICY`, `PROJECTION_POLICY`, `PRIVACY_POLICY`, `OTHER`.

### 2.2 Tabel `asset_grants`
Menyimpan ringkasan privileges / access control per aset Snowflake:

```sql
CREATE TABLE IF NOT EXISTS asset_grants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    grantee_name TEXT NOT NULL,
    grantee_type TEXT NOT NULL DEFAULT 'ROLE',
    privilege TEXT NOT NULL,
    grant_option BOOLEAN NOT NULL DEFAULT false,
    granted_by TEXT NULL,
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_grants_key
    ON asset_grants (asset_id, upper(grantee_name), upper(grantee_type), upper(privilege));
CREATE INDEX IF NOT EXISTS idx_asset_grants_asset_id ON asset_grants (asset_id);
CREATE INDEX IF NOT EXISTS idx_asset_grants_grantee ON asset_grants (upper(grantee_name));
```

Nilai standar `grantee_type`: `ROLE`, `DATABASE_ROLE`, `USER`, `SHARE`, `OTHER`.

### 2.3 Perluasan `catalog_assets` & `catalog_columns`

```sql
ALTER TABLE catalog_assets
    ADD COLUMN IF NOT EXISTS is_secure BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS snowflake_owner_role TEXT NULL;

CREATE INDEX IF NOT EXISTS idx_catalog_assets_is_secure
    ON catalog_assets (is_secure) WHERE is_secure = true;

ALTER TABLE catalog_columns
    ADD COLUMN IF NOT EXISTS is_masked BOOLEAN NOT NULL DEFAULT false;
```

Sertakan bagian `-- +goose Down` yang rapi (drop kolom & index/tabel secara aman).

---

## 3. Perubahan Kontrak Ingestion (`api/ingestion-schema.json` + Embed Copy)

Perbarui `api/ingestion-schema.json` **dan salin identik** ke `backend/internal/httpapi/schema/ingestion-schema.json`:

1. Pada `$defs.snowflake_edge.properties.edge_source.enum`:
   **APPEND** `"snowflake_semantic_view"` ke enum existing (**JANGAN hapus** `"snowflake_get_lineage"` dan `"snowflake_access_history"` dari Fase 4E–4F!) sehingga menjadi:
   `["snowflake_ddl", "snowflake_dependency", "snowflake_get_lineage", "snowflake_access_history", "snowflake_semantic_view"]`.
2. Pada `$defs.snowflake_asset.properties`, tambahkan properti opsional:
   - `"is_secure": { "type": "boolean" }`
   - `"snowflake_owner_role": { "type": "string" }` *(opsional alias; perhatikan field `"owner"` sudah ada di `snowflake_asset` dan sudah diisi `TABLE_OWNER` oleh `snowflake_extractor.py:1058` — backend wajib menerima `snowflake_owner_role` dengan fallback ke `owner`!)*
   - `"semantic_view": { "$ref": "#/$defs/snowflake_semantic_view" }`
   - `"policies": { "type": "array", "maxItems": 500, "items": { "$ref": "#/$defs/snowflake_policy_ref" } }`
   - `"grants": { "type": "array", "maxItems": 1000, "items": { "$ref": "#/$defs/snowflake_grant" } }`
   - `"policies_included": { "type": "boolean" }`
   - `"grants_included": { "type": "boolean" }`
3. Pada `$defs.lensadata_snowflake.properties`, tambahkan flag level run/finalize opsional:
   - `"policies_included": { "type": "boolean" }`
   - `"grants_included": { "type": "boolean" }`
   *(Dipakai saat `finalize=true` agar cleanup stale policies/grants dijalankan aman setelah semua batch selesai, tanpa terpotong antar batch!)*
3. Tambahkan `$defs` baru:
   - `snowflake_semantic_view` (objek opsional berisi: `logical_tables[]`, `dimensions[]`, `facts[]`, `metrics[]`, `relationships[]`, `source_tables[]`).
   - `snowflake_policy_ref` (`policy_name`, `policy_db`, `policy_schema`, `policy_fqn`, `policy_kind`, `ref_column_name?`, `ref_arg_column_names[]`, `tag_db?`, `tag_schema?`, `tag_name?`, `tag_value?`, `policy_status?`, `body_excerpt?`).
   - `snowflake_grant` (`grantee_name`, `grantee_type`, `privilege`, `grant_option`, `granted_by?`).
4. Pada `$defs.lensadata_snowflake.properties`, izinkan pengiriman metadata security secara terpisah jika suatu aset memiliki terlalu banyak grant/policy (chunking aman < 750 KB):
   - `"policy_batches"` (opsional) **atau** tetap gunakan `assets[]` yang berisi stub minimal `{asset_key, database, schema, name, policies/grants}` saat memecah batch agar struktur tetap sederhana dan kompatibel mundur. **Gunakan pendekatan kedua (pecah via `assets[]` dengan field opsional `security_only: true` atau merge non-null di backend)** — pastikan field yang tidak dikirim dalam batch lanjutan **tidak menghapus** kolom/deskripsi/DDL yang sudah di-upsert di batch sebelumnya!
5. Pastikan `additionalProperties` dan tipe field (`null` vs omitted) konsisten sehingga payload lama tanpa field baru tetap valid 100%.
6. **Selalu kirim `[]` (array kosong), bukan `null`** untuk array di worker dan test.

---

## 4. Worker Python (`worker/src/metadata_worker/snowflake_extractor.py`)

### 4.1 Toggle Konfigurasi Baru (`connection_config`)
Baca dengan `_as_bool(cfg.get(...), default)`:
- `include_semantic_views` (default `True`)
- `include_policies` (default `True`)
- `include_grants` (default `True`)

### 4.2 Perbarui `test_connection(cfg)`
Tambahkan 3 capability baru pada dict `capabilities`:
- `semantic_views_accessible`: probe `SHOW SEMANTIC VIEWS IN DATABASE <first_db>` (fallback `False` + pesan deskriptif jika edisi/privilege belum mendukung).
- `policy_references_accessible`: probe `SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.POLICY_REFERENCES WHERE 1=0`.
- `grants_accessible`: probe `SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_ROLES WHERE 1=0`.

Kegagalan salah satu capability baru **tidak** membuat `test_connection().ok` menjadi `False` jika koneksi inti & `INFORMATION_SCHEMA` berhasil (sama seperti pola `tag_references_accessible` dan `object_dependencies`).

### 4.3 Ekstraksi `is_secure` & `snowflake_owner_role`
- `TABLE_OWNER` **sudah** diambil di `_extract_objects` (`snowflake_extractor.py:997,1058`) ke `obj["owner"]`. Reuse nilai `obj["owner"]` (dan isi juga `snowflake_owner_role` bila perlu; backend fallback `COALESCE(snowflake_owner_role, owner)`).
- Untuk database dalam `databases_include`, jalankan `SHOW VIEWS IN DATABASE <db>` (dalam `try/except` warning) untuk mendapatkan kolom `is_secure` (`'true'`/`True`) per `<db>.<schema>.<name>`. Tandai `is_secure = True` pada view yang bersifat secure (contoh: `VW_SEC_EXECUTIVE_SUMMARY`).

### 4.4 Ekstraksi `SEMANTIC VIEW` (`_extract_semantic_views`)
Jika `include_semantic_views=True` (daftarkan fase `"semantic_views"` di `_run_ingest_snowflake_stateful`, simpan hasilnya ke `objects` sebelum `ckpt.save_json(run_id, "objects.json", objects)`):
1. Per database dalam `databases_include` (respect `schemas_exclude` dan skip nama yang cocok `_is_tmp_name`), jalankan:
   `SHOW SEMANTIC VIEWS IN DATABASE <quoted_db>`.
   Jika gagal karena syntax tidak didukung versi Snowflake atau insufficient privilege → catat 1 warning jelas ke `warnings[]` dan return `[]`.
2. Untuk setiap semantic view:
   - Bangun FQN 4 segmen lowercase: `build_fqn(service_name, db, schema, name)`.
   - Ambil metadata struktur via `DESCRIBE SEMANTIC VIEW <quoted_fqn>` (dan `GET_DDL('SEMANTIC VIEW', <quoted_fqn>)` sebagai best-effort).
   - Parse baris hasil `DESCRIBE SEMANTIC VIEW` (kolom standar Snowflake: `object_kind`, `object_name`, `parent_entity`, `property`, `property_value` — tangani variasi nama kolom & unquote identifier `"DB"."SCHEMA"."TABLE"` secara defensif!) menjadi:
     ```json
     {
       "logical_tables": [{"name": "...", "base_table": "db.schema.table", "primary_key": [], "comment": ""}],
       "dimensions": [{"name": "...", "table": "...", "expr": "...", "data_type": "...", "comment": ""}],
       "facts": [{"name": "...", "table": "...", "expr": "...", "data_type": "...", "comment": ""}],
       "metrics": [{"name": "...", "table": "...", "expr": "...", "comment": "", "filter": ""}],
       "relationships": [{"name": "...", "from_table": "...", "to_table": "...", "join_keys": []}],
       "source_tables": ["service.db.schema.table"]
     }
     ```
   - Set `asset_type = "semantic_view"`, `table_type = "SEMANTIC VIEW"`.
   - Map `dimensions`, `facts`, dan `metrics` ke `columns[]` (nama lowercase) dengan `meta.semantic_role` (`dimension|fact|metric`) atau simpan `comment` agar langsung terindeks di pencarian & Data Dictionary.
   - Emit **lineage edge** `source_table → semantic_view` ke `edges[]` dengan `edge_source = "snowflake_semantic_view"` (self-edge diabaikan, full lowercase 4 segmen).
3. Catat log fase `phase_done(phase="semantic_views", count=...)` dan update progress tracker.

### 4.5 Ekstraksi Policy Applied (`_attach_policies`)
Jika `include_policies=True`:
1. **Jalur utama (cepat, batch):** query `SNOWFLAKE.ACCOUNT_USAGE.POLICY_REFERENCES`:
   ```sql
   SELECT
       POLICY_DB, POLICY_SCHEMA, POLICY_NAME, POLICY_KIND, POLICY_STATUS,
       REF_DATABASE_NAME, REF_SCHEMA_NAME, REF_ENTITY_NAME, REF_ENTITY_DOMAIN,
       REF_COLUMN_NAME, REF_ARG_COLUMN_NAMES,
       TAG_DATABASE, TAG_SCHEMA, TAG_NAME
   FROM SNOWFLAKE.ACCOUNT_USAGE.POLICY_REFERENCES
   WHERE UPPER(REF_DATABASE_NAME) IN (<inlined_escaped_upper_dbs>)
     AND UPPER(REF_ENTITY_DOMAIN) IN ('TABLE', 'VIEW', 'DYNAMIC TABLE', 'MATERIALIZED VIEW')
   ```
   > **Penting (pelajaran Fase 4B):** hindari mencampur literal `%` dengan parameter `%s` di snowflake-connector; inline list database yang sudah di-escape single-quote (`'` → `''`) seperti di `extract_query_history_lineage`.
2. **Fallback per objek** jika `ACCOUNT_USAGE.POLICY_REFERENCES` gagal privilege:
   Gunakan `TABLE(<db>.INFORMATION_SCHEMA.POLICY_REFERENCES(REF_ENTITY_NAME => '<fqn>', REF_ENTITY_DOMAIN => 'TABLE'))` (untuk table/view/dynamic table). Catat warning ringkas jika tetap gagal.
3. Normalisasi:
   - `policy_fqn = f"{policy_db}.{policy_schema}.{policy_name}".lower()` (hilangkan segmen kosong).
   - `policy_kind` uppercase (`MASKING_POLICY`, `ROW_ACCESS_POLICY`, `AGGREGATION_POLICY`, `PROJECTION_POLICY`, `PRIVACY_POLICY`, selain itu `OTHER`).
   - `ref_column_name` dinormalisasi ke `.lower()` (atau `None` untuk table-level policy).
   - `ref_arg_column_names` dinormalisasi ke list string lowercase (tangani jika Snowflake mengembalikan JSON string array).
   - Jika `tag_name` terisi (tag-based policy), sertakan `tag_db`/`tag_schema`/`tag_name`.
4. Pasang ke `obj["policies"]` (selalu `[]` jika kosong).
5. **Kolom masked:** bila sebuah kolom memiliki policy `policy_kind == "MASKING_POLICY"`, tandai `col["is_masked"] = True` (tetapi backend tetap akan menghitung ulang secara deterministik dari `asset_policies`).
6. Catat log fase `phase_done(phase="policies", refs=...)`.

### 4.6 Ekstraksi Security Grants (`_attach_grants`)
Jika `include_grants=True`:
1. **Jalur utama (cepat, batch):** query `SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_ROLES`:
   ```sql
   SELECT
       TABLE_CATALOG, TABLE_SCHEMA, NAME, GRANTED_ON,
       PRIVILEGE, GRANTEE_NAME, GRANTED_TO, GRANT_OPTION, GRANTED_BY
   FROM SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_ROLES
   WHERE DELETED_ON IS NULL
     AND UPPER(TABLE_CATALOG) IN (<inlined_escaped_upper_dbs>)
     AND UPPER(GRANTED_ON) IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW', 'DYNAMIC TABLE', 'SEMANTIC VIEW')
   ```
2. **Fallback terbatas** bila `ACCOUNT_USAGE.GRANTS_TO_ROLES` tidak dapat diakses: `SHOW GRANTS ON <TABLE|VIEW|SEMANTIC VIEW> <quoted_fqn>` (batasi agar run tidak meledak jika ada ratusan objek; catat warning jika di-skip/terbatas).
3. Dedupe `(asset_key, grantee_name.upper(), grantee_type.upper(), privilege.upper())`.
4. Pasang ke `obj["grants"]` (selalu `[]` jika kosong).
5. Catat log fase `phase_done(phase="grants", grants=...)`.

### 4.7 Penanganan `SECURE VIEW` saat `GET_DDL`
Pada `_attach_ddl`:
- Jika `obj.get("is_secure")` bernilai `True` dan `GET_DDL` melempar exception insufficient privilege / view definition unavailable:
  - Log dengan event `secure_view_ddl_restricted` (level `info`), bukan `sql_error` menakutkan.
  - Tambahkan warning ramah: `"DDL restricted for secure view <db>.<schema>.<name>; lineage falls back to OBJECT_DEPENDENCIES."`
  - Pastikan `obj["is_secure"] = True` dan `obj["ddl"] = ""` tetap dikirim.

### 4.8 Chunking (`build_snowflake_events`) & Trailing `finalize`
- Pertahankan batas aman `<= 750 KB` / `<= 150` aset per event agar selalu di bawah limit body API `1 MiB`.
- Bila `policies[]` atau `grants[]` membuat 1 event melebihi batas, pecah ke batch tambahan dengan `finalize: false` (**tetap jaga arsitektur Fase 4D** di mana trailing empty `lensadata_snowflake` event dengan `finalize: true` dikirim paling akhir setelah `query_history`/`access_history`!).
- Kirim `policies_included` / `grants_included` di level `lensadata_snowflake` pada trailing `finalize: true` event (serta per aset saat semua policies/grants aset itu utuh dalam 1 batch) agar backend dapat melakukan stale cleanup secara aman lintas batch tanpa menghapus policy/grant dari batch sebelumnya!

---

## 5. Backend Go

### 5.1 Query `sqlc` (`backend/db/queries/services.sql` & `catalog.sql`)
Tambahkan query berikut lalu jalankan `sqlc generate` dari `backend/db`:
1. `UpsertAssetPolicy` (ON CONFLICT `(asset_id, lower(policy_fqn), upper(policy_kind), COALESCE(lower(ref_column_name), '')) DO UPDATE ...`).
2. `DeleteStaleAssetPolicies` (`DELETE FROM asset_policies WHERE asset_id = @asset_id AND (last_seen_run_id IS NULL OR last_seen_run_id <> @run_id)`).
3. `ListAssetPoliciesByAssetID` (`ORDER BY policy_kind, ref_column_name NULLS FIRST, policy_fqn`).
4. `ResetColumnMaskedFlagsForAsset` (`UPDATE catalog_columns SET is_masked = false WHERE asset_id = @asset_id`).
5. `MarkMaskedColumnsForAsset` (`UPDATE catalog_columns SET is_masked = true WHERE asset_id = @asset_id AND lower(name) IN (SELECT lower(ref_column_name) FROM asset_policies WHERE asset_id = @asset_id AND upper(policy_kind) = 'MASKING_POLICY' AND ref_column_name IS NOT NULL)`).
6. `UpsertAssetGrant` (ON CONFLICT `(asset_id, upper(grantee_name), upper(grantee_type), upper(privilege)) DO UPDATE ...`).
7. `DeleteStaleAssetGrants` (`DELETE FROM asset_grants WHERE asset_id = @asset_id AND (last_seen_run_id IS NULL OR last_seen_run_id <> @run_id)`).
8. `ListAssetGrantsByAssetID` (`ORDER BY grantee_name, privilege`).
9. Perbarui `UpsertSnowflakeAsset` untuk menyimpan `is_secure` dan `snowflake_owner_role` (non-destructive: `COALESCE(NULLIF(@snowflake_owner_role::text, ''), catalog_assets.snowflake_owner_role)`).
10. Perbarui `GetCatalogAsset` / `GetCatalogAssetByFQN` untuk mengembalikan `is_secure`, `snowflake_owner_role`.
11. Perbarui `ListCatalogColumns` / `ListCatalogColumnsForAssets` untuk mengembalikan `is_masked`.
12. Perbarui `ListCatalogAssets`, `CountCatalogAssets`, `ListCatalogAssetsILike`, `CountCatalogAssetsILike` untuk mendukung filter opsional:
    - `has_policy` (`boolean`, `EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id)`)
    - `policy_kind` (`text`, `EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id AND upper(p.policy_kind) = upper(@policy_kind))`)
    - `is_secure` (`boolean`, `a.is_secure = @is_secure`)

### 5.2 Ingestion Service (`backend/internal/catalog/snowflake.go`) & Priority Map (`catalog.go`)
- Tambahkan struct `SnowflakeSemanticView`, `SnowflakePolicyRef`, `SnowflakeGrant` serta field opsional di `SnowflakeAsset`: `IsSecure`, `SnowflakeOwnerRole` (fallback ke `Owner` bila kosong), `SemanticView`, `Policies`, `PoliciesIncluded`, `Grants`, `GrantsIncluded`, serta di `SnowflakeFacet`: `PoliciesIncluded`, `GrantsIncluded`.
- Tambahkan counter di `SnowflakeIngestResult`: `PoliciesUpserted`, `GrantsUpserted` (dan log ke `ingestion_runs.summary`).
- Saat upsert aset:
  - Jika `asset.SemanticView != nil`, simpan ke `meta.snowflake.semantic_view` melalui `merge_asset_meta` (tidak menghapus `meta.dbt`).
  - Upsert semua `Policies` dengan `last_seen_run_id = runID`, dan upsert semua `Grants` dengan `last_seen_run_id = runID`.
  - **Stale cleanup aman multi-batch:**
    - Jika `asset.PoliciesIncluded` (1 batch utuh) **atau** saat `facet.Finalize && facet.PoliciesIncluded` (untuk aset yang dilihat pada `runID` di service tersebut): hapus stale via `DeleteStaleAssetPolicies` (`last_seen_run_id IS NULL OR last_seen_run_id <> runID`), lalu jalankan `ResetColumnMaskedFlagsForAsset` + `MarkMaskedColumnsForAsset`.
    - Jika `asset.GrantsIncluded` (1 batch utuh) **atau** saat `facet.Finalize && facet.GrantsIncluded`: hapus stale via `DeleteStaleAssetGrants`.
    - **Penting:** jangan pernah memanggil `DeleteStale*` ketika `PoliciesIncluded`/`GrantsIncluded` bernilai `false`!
  - Di `processSnowflakeEdges`: terima `edge_source = "snowflake_semantic_view"` (selain `snowflake_ddl`, `snowflake_dependency`, `snowflake_get_lineage`, `snowflake_access_history`), simpan di `lineage_edges`, dan panggil `ReconcileForEdges`.
  - Di `backend/internal/httpapi/catalog.go` (`buildLineageGraph`): tambahkan `"snowflake_semantic_view": 4` ke map `priority` (`dbt: 5, snowflake_ddl: 4, snowflake_semantic_view: 4, snowflake_dependency: 3, query_history: 2, snowflake_access_history: 2, snowflake_get_lineage: 1`).
- **Zero-data-loss check:** pastikan batch yang hanya membawa `grants`/`policies` tidak menghapus `description`, `ddl`, `columns`, `meta.dbt`, atau `tags`.

### 5.3 HTTP API (`backend/internal/httpapi/catalog.go`, `routes.go`, `nuke.go`)
1. `GET /api/v1/catalog/assets` & `/summary`: terima query param baru:
   - `has_policy=true|false`
   - `policy_kind=MASKING_POLICY|ROW_ACCESS_POLICY|AGGREGATION_POLICY|PROJECTION_POLICY|PRIVACY_POLICY`
   - `is_secure=true|false`
   - `asset_type=semantic_view` (sudah didukung otomatis!)
2. `GET /api/v1/catalog/assets/{id}` & `GET /api/v1/catalog/assets/by-fqn/{fqn}`:
   - Tambahkan field `is_secure`, `snowflake_owner_role`, `semantic_view` (jika ada), dan `security`:
     ```json
     {
       "is_secure": false,
       "snowflake_owner_role": "RL_DATA_ENGINEER",
       "policy_count": 3,
       "masking_policy_count": 2,
       "row_access_policy_count": 1,
       "aggregation_policy_count": 0,
       "projection_policy_count": 0,
       "grant_count": 12,
       "policies": [...]
     }
     ```
   - Pada `columns[]`, sertakan `is_masked: boolean` dan `masking_policies: string[]` (atau lookup di UI dari `security.policies`).
3. Endpoint baru: **`GET /api/v1/catalog/assets/{id}/security`** (RBAC sama dengan detail aset via `requireCatalogAccess` + cek `scope.allows(domainID)`):
   - Mengembalikan `{asset_id, fqn, is_secure, snowflake_owner_role, counts: {...}, policies: [...], grants: [...]}`.
4. `backend/internal/httpapi/nuke.go`: tambahkan delete `asset_policies` dan `asset_grants` **sebelum** `DELETE FROM catalog_assets`.
5. Perbarui `api/openapi.yaml` dengan schema baru (`AssetSecurityDetail`, `AssetPolicy`, `AssetGrant`, `SemanticViewMetadata`, filter baru pada `/catalog/assets`, field `is_masked`/`is_secure`/`snowflake_owner_role`), lalu jalankan `cd frontend && npm run generate:api`.

---

## 6. Frontend React (`frontend/src/`)

1. **API client (`frontend/src/api/client.ts`):**
   - Tambah method `assetSecurity(id)` → `GET /api/v1/catalog/assets/{id}/security`.
   - Tambah parameter `has_policy`, `policy_kind`, `is_secure` pada `catalogAssets(...)`.
2. **Badge Palette (`frontend/src/lib/badges.ts`):**
   - Di `typeBadgeClass`: tambahkan case `'semantic_view'` (mis. cyan/indigo pastel: `bg-cyan-50 text-cyan-700 border-cyan-200 dark:bg-cyan-950/40 dark:text-cyan-300 dark:border-cyan-800`).
   - Tambahkan `policyKindBadgeClass(kind)`: `MASKING_POLICY` → amber, `ROW_ACCESS_POLICY` → rose, `AGGREGATION_POLICY` → purple, `PROJECTION_POLICY` → sky, `PRIVACY_POLICY` → violet, default → slate.
   - Tambahkan `secureBadgeClass` (ikon `Lock` / amber-slate soft) dan `maskedBadgeClass` (amber soft + ikon `EyeOff`).
3. **Asset Detail (`frontend/src/pages/asset-detail.tsx`):**
   - Perluas `Tab` dan `TAB_KEYS` menjadi:
     `schema | quality | profile | properties | sql | lineage | security`
     (route `/table/:fqn/security` otomatis jalan via `<Route path="/table/:fqn/:tab" />`).
   - **Header aset:** tampilkan badge **`Secure`** bila `asset.is_secure`, dan badge ringkas jumlah policy bila `security.policy_count > 0` (klik langsung pindah ke tab `Security`).
   - **Tab `Security` (baru):**
     - KPI strip: `Owner Role`, `Secure Object`, `Masking Policies`, `Row Access`, `Aggregation`, `Grants`.
     - Tabel **Policies Applied**: kolom `Policy`, `Kind` (badge), `Target Column` (atau `Table-level`), `Args`, `Source` (`Direct` vs `Tag: <tag_name>`), `Status`.
     - Tabel **Grants & Privileges**: toolbar pencarian by grantee/privilege + tabel `Grantee`, `Type`, `Privilege`, `Grant Option`, `Granted By`.
     - Empty state yang ramah jika service Snowflake belum mengaktifkan `include_policies`/`include_grants` atau privilege `ACCOUNT_USAGE` belum diberikan.
   - **Tab `Schema`:**
     - Tampilkan badge kecil **`Masked`** (ikon `EyeOff`, tooltip nama masking policy) pada kolom dengan `is_masked === true`.
     - Bila `asset.asset_type === 'semantic_view'` dan `semantic_view` tersedia, tampilkan panel terstruktur **Logical Tables**, **Dimensions**, **Facts**, **Metrics**, dan **Relationships** (di atas/bersampingan dengan daftar kolom).
   - **Tab `SQL`:**
     - Bila `asset.is_secure === true` dan `ddl` kosong, tampilkan info banner: *"DDL is hidden by Snowflake for this Secure View. Lineage is resolved from OBJECT_DEPENDENCIES."*
4. **Explore (`frontend/src/pages/discover.tsx`):**
   - Tambahkan **`Semantic View`** ke filter Asset Type (`SelectMenu`).
   - Tambahkan filter **`Security / Policy`** (`Any`, `Has Policy`, `Masking Policy`, `Row Access Policy`, `Aggregation Policy`, `Secure Only`) menggunakan `SelectMenu` (sinkron dengan URL query param).
   - Pada kartu/baris hasil, tampilkan badge **`Secure`** bila `is_secure` dan badge ringkas **`Policy (N)`** bila relevan.
5. **Service Editor Drawer (`frontend/src/components/ingestion/service-editor-drawer.tsx`):**
   - Tambahkan 3 field boolean pada form config Snowflake (default `true`):
     - `include_semantic_views` — *"Include Semantic Views (SHOW / DESCRIBE SEMANTIC VIEW)"*
     - `include_policies` — *"Include Policies Applied (Masking, Row Access, Aggregation, Tag-based)"*
     - `include_grants` — *"Include Grants / Privileges (GRANTS_TO_ROLES)"*
   - Tambahkan 3 baris ke `CAPABILITY_ROWS`:
     - `semantic_views_accessible` — label `SEMANTIC VIEWS`
     - `policy_references_accessible` — label `POLICY_REFERENCES`
     - `grants_accessible` — label `GRANTS_TO_ROLES`

---

## 7. Rencana Pengujian & Verifikasi (Wajib Lulus)

### 7.1 Unit & Integration Tests
1. **Worker (`pytest` di Docker):**
   - Parsing `SHOW SEMANTIC VIEWS` + `DESCRIBE SEMANTIC VIEW` (logical tables, dimensions, facts, metrics, relationships, source_tables, edge `snowflake_semantic_view`).
   - Graceful warning saat `SHOW SEMANTIC VIEWS` gagal/tidak didukung.
   - Parsing `ACCOUNT_USAGE.POLICY_REFERENCES` (direct masking, row access, aggregation, tag-based policy) + fallback `INFORMATION_SCHEMA.POLICY_REFERENCES`.
   - Parsing `GRANTS_TO_ROLES` + dedupe + graceful warning.
   - `SECURE VIEW`: `GET_DDL` ditolak → `is_secure=True`, warning ramah, tidak gagal.
   - Chunking batch dengan banyak grants/policies tetap `< 750 KB` dan lolos validasi `api/ingestion-schema.json`.
   - Query policy/grants **tidak** menggunakan parameter `%s` bercampur literal `%`.
2. **Backend (`go vet ./... && go test -count=1 ./...` di Docker):**
   - Tambah `backend/internal/integration/m0_semantic_security_test.go`:
     - Ingest `semantic_view` + lineage edge `source_table → semantic_view` (muncul di `/catalog/assets/{id}` graph & `/impact`).
     - Ingest `policies[]` (masking + row access + tag-based) → `asset_policies` terisi, `catalog_columns.is_masked=true` pada kolom yang tepat.
     - Re-ingest tanpa 1 policy (dengan `policies_included=true`) → policy lama terhapus dan `is_masked` kembali `false`.
     - Re-ingest dengan `policies_included=false` → policy lama **tidak** terhapus.
     - Ingest `grants[]` → `asset_grants` terisi & idempotent.
     - `GET /api/v1/catalog/assets/{id}/security` (200 untuk reader berhak, 403 di luar domain & untuk `norole@`).
     - List filter `asset_type=semantic_view`, `has_policy=true`, `policy_kind=MASKING_POLICY`, `is_secure=true`.
     - Zero-data-loss: ingest security/policy tidak menghapus `meta.dbt`, `description`, atau `edge_source='dbt'`.
   - Perbarui `TestNukeAssetsTx_Rollback` untuk memverifikasi `asset_policies` dan `asset_grants` bersih.
3. **Frontend (`npm run lint && npx tsc --noEmit && npm run build` di Docker):**
   - 0 error lint, 0 `<select` native baru (`Select-String -Pattern "<select" frontend\src\**\*.tsx`), typecheck & build bersih.

### 7.2 Verifikasi Live Snowflake (`DEV_ENT_AMMAN_DATA`)
Jika kredensial service Snowflake aktif di UI (`/settings/ingestion`):
1. Klik **Test Connection** → pastikan capability checklist menampilkan status `SEMANTIC VIEWS`, `POLICY_REFERENCES`, `GRANTS_TO_ROLES`.
2. Jalankan **Run Now** dan verifikasi di UI:
   - `TBL_DP_OPERATOR_EMPLOYEE`: tab **Security** menampilkan `MP_MASK_PII_NAME` (`AH_NAME`) dan `MP_MASK_EMPLOYEE_ID` (`EMPLOYEE_ID`); tab **Schema** menampilkan badge `Masked` pada dua kolom tersebut.
   - Tabel maintenance (`COST`): menampilkan `MP_MASK_COST_AMOUNT`.
   - `TBL_DP_F_OPERATION_HAUL`: menampilkan `ROW_ACCESS_POLICY` `RAP_BY_SITE` pada `SITE`.
   - `VW_SEC_EXECUTIVE_SUMMARY`: memiliki badge **`Secure`**, tab **SQL** menampilkan notice ramah secure view (bukan error mentah), tab **Lineage** tetap menampilkan upstream dari `OBJECT_DEPENDENCIES`.
   - Jika akun mendukung `SEMANTIC VIEW`: buat 1 semantic view uji (atau pakai yang sudah ada), re-ingest, dan verifikasi muncul di `/explore?asset_type=semantic_view` beserta dimensi/fakta/metric & edge ke tabel sumber.
3. Jangan lupa jalankan `docker compose -f deploy/docker-compose.yaml restart frontend` bila container `api` di-recreate.

---

## 8. Dokumentasi & Checklist Selesai (DoD)

- [ ] Migrasi `00021_semantic_views_and_security.sql` berjalan bersih (up & down idempotent).
- [ ] `sqlc generate` sudah dijalankan dan hasil `backend/internal/db/*.go` di-commit.
- [ ] `api/ingestion-schema.json` dan `backend/internal/httpapi/schema/ingestion-schema.json` identik (dan enum `snowflake_get_lineage` + `snowflake_access_history` tetap utuh!).
- [ ] `api/openapi.yaml` diperbarui dan `frontend/src/api/schema.d.ts` diregenerate.
- [ ] `nuke.go` + `TestNukeAssetsTx_Rollback` mencakup `asset_policies` dan `asset_grants`.
- [ ] Fase baru (`semantic_views`, `policies`, `grants`) terintegrasi ke `_run_ingest_snowflake_stateful` & checkpoint.
- [ ] Semua test worker (`pytest`), backend (`go vet` + `go test`), dan frontend (`lint` + `tsc` + `build`) lulus di Docker.
- [ ] UI `/explore`, `/table/:fqn/schema`, `/table/:fqn/security`, `/table/:fqn/sql`, dan `ServiceEditorDrawer` terverifikasi visual (light & dark mode).
- [ ] Perbarui status Milestone 0 di `AMMAN_REQUIREMENTS/requirements.md` dan catat migrasi `00021` di `MEMORY.md` / `README.md`.
