/* ============================================================================
   SNOWFLAKE ENTERPRISE SETUP SCRIPT FOR LENSADATA INGESTION TESTING
   ============================================================================
   Project Mirror : data_platform (dbt v1.9.11, target: DEV_ENT_AMMAN_DATA)
   Timezone       : Asia/Makassar (WITA, UTC+08:00)
   Purpose        : Mensimulasikan lingkungan Snowflake setingkat corporate
                    untuk menguji catalog, lineage, tagging, governance,
                    query history, profiling, dan fitur lanjutan di LensaData.

   CARA MENJALANKAN DI SNOWSIGHT:
   1. Buka SQL Worksheet baru di Snowsight.
   2. Jalankan per-SECTION secara berurutan (Section 1 -> Section 11).
   3. Pastikan role aktif pada Section 1-4 & 10-11 adalah ACCOUNTADMIN
      (atau SYSADMIN/SECURITYADMIN sesuai komentar masing-masing blok).
   4. Catatan Trial Account:
      - Beberapa fitur (Masking Policy, Row Access Policy, Aggregation Policy,
        Search Optimization, Dynamic Tables, Alerts, DMFs) tersedia di edisi
        Enterprise / Business Critical (default kebanyakan Snowflake Trial).
      - Blok ACCOUNT_USAGE membutuhkan latency 45 menit - 3 jam setelah akun
        aktif untuk menampilkan histori query/task/metering.
      - Ganti placeholder password & RSA public key sebelum dipakai di prod.
   ============================================================================ */


-- ============================================================================
-- SECTION 1: ACCOUNT BASELINE, RBAC HIERARCHY & SECURITY POLICIES
-- Role: ACCOUNTADMIN / SECURITYADMIN
-- ============================================================================
USE ROLE ACCOUNTADMIN;

-- Set session timezone ke WITA (+08:00) mengikuti konvensi project dbt
ALTER SESSION SET TIMEZONE = 'Asia/Makassar';
ALTER SESSION SET QUERY_TAG = '{"project":"data_platform","env":"dev","script":"enterprise_setup"}';

-- 1.1 Functional & Access Roles (Enterprise RBAC Hierarchy)
USE ROLE SECURITYADMIN;

CREATE ROLE IF NOT EXISTS RL_DATA_PLATFORM_OWNER
    COMMENT = 'Owner penuh untuk database, schema, dan objek data_platform.';

CREATE ROLE IF NOT EXISTS RL_INGESTION_LENSADATA
    COMMENT = 'Service role read-only & metadata discovery untuk ingestion LensaData.';

CREATE ROLE IF NOT EXISTS RL_DBT_TRANSFORMER
    COMMENT = 'Service role untuk eksekusi pipeline transformasi dbt (build/test/snapshot).';

CREATE ROLE IF NOT EXISTS RL_DATA_ENGINEER
    COMMENT = 'Role untuk Data Engineer mengembangkan model bronze/silver/gold.';

CREATE ROLE IF NOT EXISTS RL_DATA_STEWARD
    COMMENT = 'Role untuk Data Steward mengelola tag, masking policy, dan governance.';

CREATE ROLE IF NOT EXISTS RL_DATA_SCIENTIST
    COMMENT = 'Role untuk tim analytics/ML mengakses layer silver, gold, dan ML_AI.';

CREATE ROLE IF NOT EXISTS RL_ANALYST_BI
    COMMENT = 'Role BI / dashboard (Power BI, Superset, Tableau) hanya akses SCH_GOLD.';

CREATE ROLE IF NOT EXISTS RL_VALUE_CHAIN_READ
    COMMENT = 'Role lintas divisi untuk membaca data value chain yang sudah terkurasi.';

CREATE ROLE IF NOT EXISTS RL_READONLY_OPS
    COMMENT = 'Role monitoring operasional & FinOps (SCH_UTILITY & DBT_TEST__AUDIT).';

-- Role Hierarchy
GRANT ROLE RL_READONLY_OPS       TO ROLE RL_DATA_ENGINEER;
GRANT ROLE RL_VALUE_CHAIN_READ   TO ROLE RL_ANALYST_BI;
GRANT ROLE RL_VALUE_CHAIN_READ   TO ROLE RL_DATA_SCIENTIST;
GRANT ROLE RL_ANALYST_BI         TO ROLE RL_DATA_ENGINEER;
GRANT ROLE RL_DATA_ENGINEER      TO ROLE RL_DATA_PLATFORM_OWNER;
GRANT ROLE RL_DBT_TRANSFORMER    TO ROLE RL_DATA_PLATFORM_OWNER;
GRANT ROLE RL_DATA_STEWARD       TO ROLE RL_DATA_PLATFORM_OWNER;
GRANT ROLE RL_INGESTION_LENSADATA TO ROLE RL_DATA_PLATFORM_OWNER;
GRANT ROLE RL_DATA_PLATFORM_OWNER TO ROLE SYSADMIN;

-- 1.2 Service Account untuk LensaData & dbt (Template Password + Key-Pair)
-- GANTI password sebelum dijalankan!
CREATE USER IF NOT EXISTS SVC_LENSADATA_INGEST
    PASSWORD             = 'GantiDenganPasswordKuat!2026'
    LOGIN_NAME           = 'SVC_LENSADATA_INGEST'
    DISPLAY_NAME         = 'LensaData Metadata Ingestion'
    DEFAULT_ROLE         = RL_INGESTION_LENSADATA
    DEFAULT_WAREHOUSE    = WH_OPS_XS
    MUST_CHANGE_PASSWORD = FALSE
    COMMENT              = 'Service account untuk Snowflake ingestion LensaData.';

GRANT ROLE RL_INGESTION_LENSADATA TO USER SVC_LENSADATA_INGEST;

CREATE USER IF NOT EXISTS SVC_DBT_RUNNER
    PASSWORD             = 'GantiDenganPasswordDBT!2026'
    LOGIN_NAME           = 'SVC_DBT_RUNNER'
    DISPLAY_NAME         = 'dbt Core / Cloud Runner'
    DEFAULT_ROLE         = RL_DBT_TRANSFORMER
    DEFAULT_WAREHOUSE    = WH_TRANSFORM_S
    MUST_CHANGE_PASSWORD = FALSE
    COMMENT              = 'Service account untuk menjalankan dbt run/test/build.';

GRANT ROLE RL_DBT_TRANSFORMER TO USER SVC_DBT_RUNNER;

-- Template Key-Pair Auth (disarankan untuk production):
-- ALTER USER SVC_LENSADATA_INGEST SET RSA_PUBLIC_KEY='MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A...';

-- 1.3 Password & Session Policy (Dipindahkan ke Section 4.5)
-- Catatan: Di Snowflake, PASSWORD POLICY dan SESSION POLICY adalah objek level schema,
-- sehingga harus dibuat setelah database DEV_ENT_AMMAN_DATA dan schema SCH_GOVERNANCE ada.

-- Network Policy template (sesuaikan IP kantor / egress server LensaData)
-- CREATE NETWORK POLICY NP_CORP_OFFICE
--     ALLOWED_IP_LIST = ('203.0.113.0/24')
--     BLOCKED_IP_LIST = ()
--     COMMENT         = 'Whitelisting IP kantor & server LensaData.';


-- ============================================================================
-- SECTION 2: MULTI-TIER VIRTUAL WAREHOUSES & FINOPS RESOURCE MONITORS
-- Role: ACCOUNTADMIN / SYSADMIN
-- ============================================================================
USE ROLE ACCOUNTADMIN;

-- Resource Monitor level trial-safe agar kredit tidak habis tiba-tiba
CREATE RESOURCE MONITOR IF NOT EXISTS RM_TRIAL_GUARDRAIL
    WITH
        CREDIT_QUOTA = 50
        FREQUENCY    = MONTHLY
        START_TIMESTAMP = IMMEDIATELY
    TRIGGERS
        ON 50  PERCENT DO NOTIFY
        ON 80  PERCENT DO NOTIFY
        ON 95  PERCENT DO SUSPEND
        ON 100 PERCENT DO SUSPEND_IMMEDIATE;

CREATE RESOURCE MONITOR IF NOT EXISTS RM_TRANSFORM_DAILY
    WITH
        CREDIT_QUOTA = 15
        FREQUENCY    = DAILY
        START_TIMESTAMP = IMMEDIATELY
    TRIGGERS
        ON 75  PERCENT DO NOTIFY
        ON 95  PERCENT DO SUSPEND
        ON 100 PERCENT DO SUSPEND_IMMEDIATE;

USE ROLE SYSADMIN;

CREATE WAREHOUSE IF NOT EXISTS WH_INGEST_XS
    WAREHOUSE_SIZE      = 'XSMALL'
    AUTO_SUSPEND        = 60
    AUTO_RESUME         = TRUE
    INITIALLY_SUSPENDED = TRUE
    STATEMENT_TIMEOUT_IN_SECONDS = 900
    COMMENT             = 'Warehouse ringan untuk raw ingestion, COPY INTO, Snowpipe/Stage.';

CREATE WAREHOUSE IF NOT EXISTS WH_TRANSFORM_S
    WAREHOUSE_SIZE      = 'SMALL'
    AUTO_SUSPEND        = 60
    AUTO_RESUME         = TRUE
    INITIALLY_SUSPENDED = TRUE
    MIN_CLUSTER_COUNT   = 1
    MAX_CLUSTER_COUNT   = 2
    SCALING_POLICY      = 'ECONOMY'
    STATEMENT_TIMEOUT_IN_SECONDS = 1800
    COMMENT             = 'Warehouse untuk dbt transformasi, Dynamic Tables, dan Task DAG.';

CREATE WAREHOUSE IF NOT EXISTS WH_BI_M
    WAREHOUSE_SIZE      = 'MEDIUM'
    AUTO_SUSPEND        = 120
    AUTO_RESUME         = TRUE
    INITIALLY_SUSPENDED = TRUE
    MIN_CLUSTER_COUNT   = 1
    MAX_CLUSTER_COUNT   = 3
    SCALING_POLICY      = 'STANDARD'
    STATEMENT_TIMEOUT_IN_SECONDS = 300
    COMMENT             = 'Warehouse untuk BI dashboard & ad-hoc query user bisnis.';

CREATE WAREHOUSE IF NOT EXISTS WH_ML_AI_S
    WAREHOUSE_SIZE      = 'SMALL'
    AUTO_SUSPEND        = 60
    AUTO_RESUME         = TRUE
    INITIALLY_SUSPENDED = TRUE
    STATEMENT_TIMEOUT_IN_SECONDS = 3600
    COMMENT             = 'Warehouse untuk feature engineering, Python UDF, dan workload ML/AI.';

CREATE WAREHOUSE IF NOT EXISTS WH_OPS_XS
    WAREHOUSE_SIZE      = 'XSMALL'
    AUTO_SUSPEND        = 60
    AUTO_RESUME         = TRUE
    INITIALLY_SUSPENDED = TRUE
    STATEMENT_TIMEOUT_IN_SECONDS = 600
    COMMENT             = 'Warehouse khusus LensaData metadata ingestion, DQ, dan FinOps monitoring.';

USE ROLE ACCOUNTADMIN;
ALTER WAREHOUSE WH_INGEST_XS   SET RESOURCE_MONITOR = RM_TRIAL_GUARDRAIL;
ALTER WAREHOUSE WH_TRANSFORM_S SET RESOURCE_MONITOR = RM_TRANSFORM_DAILY;
ALTER WAREHOUSE WH_BI_M        SET RESOURCE_MONITOR = RM_TRIAL_GUARDRAIL;
ALTER WAREHOUSE WH_ML_AI_S     SET RESOURCE_MONITOR = RM_TRIAL_GUARDRAIL;
ALTER WAREHOUSE WH_OPS_XS      SET RESOURCE_MONITOR = RM_TRIAL_GUARDRAIL;

-- Aktifkan warehouse default untuk sisa setup script
USE WAREHOUSE WH_TRANSFORM_S;


-- ============================================================================
-- SECTION 3: DATABASE & MEDALLION SCHEMAS
-- Role: SYSADMIN
-- ============================================================================
USE ROLE SYSADMIN;

CREATE DATABASE IF NOT EXISTS DEV_ENT_AMMAN_DATA
    DATA_RETENTION_TIME_IN_DAYS = 7
    COMMENT = 'Enterprise Data Platform (DEV) - Mirror dari project dbt data_platform.';

-- Opsional database PRD kosong sebagai simulasi multi-environment
CREATE DATABASE IF NOT EXISTS PRD_ENT_AMMAN_DATA
    DATA_RETENTION_TIME_IN_DAYS = 30
    COMMENT = 'Enterprise Data Platform (PRD) - Placeholder multi-env untuk test LensaData.';

USE DATABASE DEV_ENT_AMMAN_DATA;

CREATE SCHEMA IF NOT EXISTS SCH_BRONZE
    DATA_RETENTION_TIME_IN_DAYS = 7
    COMMENT = 'Raw/Landing zone replika sistem sumber (Jigsaw, AMT, Asset Health, SAP, PI, TTC).';

CREATE SCHEMA IF NOT EXISTS SCH_APPLICATION
    DATA_RETENTION_TIME_IN_DAYS = 7
    COMMENT = 'Data hasil aplikasi internal (ekstraksi dokumen AI/LLM, workflow metadata).';

CREATE SCHEMA IF NOT EXISTS SCH_SILVER
    DATA_RETENTION_TIME_IN_DAYS = 14
    COMMENT = 'Conformed SCD2 dimensions, cleaned facts, dan reference tables (mirror dbt SCH_SILVER).';

CREATE SCHEMA IF NOT EXISTS SCH_GOLD
    DATA_RETENTION_TIME_IN_DAYS = 30
    COMMENT = 'Consumption layer: Dynamic Tables, Materialized Views, Secure Views, KPI marts.';

CREATE SCHEMA IF NOT EXISTS SCH_UTILITY
    DATA_RETENTION_TIME_IN_DAYS = 14
    COMMENT = 'Operational observability, task runs, warehouse cost & Cortex AI cost tracking.';

CREATE SCHEMA IF NOT EXISTS SCH_GOVERNANCE
    DATA_RETENTION_TIME_IN_DAYS = 30
    COMMENT = 'Pusat tag taxonomy, masking policy, row access policy, aggregation policy, dan DMF.';

CREATE SCHEMA IF NOT EXISTS SCH_ML_AI
    DATA_RETENTION_TIME_IN_DAYS = 14
    COMMENT = 'Feature store, anomaly detection output, UDF, dan Stored Procedures.';

CREATE SCHEMA IF NOT EXISTS DBT_TEST__AUDIT
    DATA_RETENTION_TIME_IN_DAYS = 14
    COMMENT = 'Hasil audit dbt test & pencatatan skor Data Quality (dq_store_scores / failures).';

-- Siapkan schema inti di PRD juga (untuk simulasi env switcher di LensaData)
CREATE SCHEMA IF NOT EXISTS PRD_ENT_AMMAN_DATA.SCH_SILVER COMMENT = 'Production Silver layer.';
CREATE SCHEMA IF NOT EXISTS PRD_ENT_AMMAN_DATA.SCH_GOLD   COMMENT = 'Production Gold layer.';


-- ============================================================================
-- SECTION 4: GOVERNANCE — TAG TAXONOMY & DATA PROTECTION POLICIES
-- Role: ACCOUNTADMIN / SYSADMIN
-- ============================================================================
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOVERNANCE;

-- 4.1 Object Tags (Mengikuti meta dbt manifest.json)
CREATE TAG IF NOT EXISTS TAG_DATA_PRODUCT
    ALLOWED_VALUES 'DP01-F01', 'DP01-F02', 'DP02-F01', 'DP03-F01', 'DP04-F01', 'PLATFORM-OPS'
    COMMENT = 'Kode Data Product resmi di enterprise catalog.';

CREATE TAG IF NOT EXISTS TAG_DATA_DOMAIN
    ALLOWED_VALUES
        'Equipment & Haulage Operations',
        'Fuel Measurement & Refueling',
        'Process & Smelter Operation',
        'Tyre Management',
        'Mine Planning & Survey',
        'Platform & FinOps'
    COMMENT = 'Domain bisnis pemilik dataset.';

CREATE TAG IF NOT EXISTS TAG_DATA_OWNER
    COMMENT = 'Tim/role pemilik data (misal: data_platform, mining_ops, finance).';

CREATE TAG IF NOT EXISTS TAG_SOURCE_SYSTEM
    ALLOWED_VALUES 'JIGSAW', 'AMT', 'ASSET_HEALTH', 'SAP', 'PI_SYSTEM', 'TTC', 'CCLAS', 'ENVIROMON', 'INTERNAL_APP', 'SNOWFLAKE_USAGE', 'DBT'
    COMMENT = 'Sistem sumber asal data.';

CREATE TAG IF NOT EXISTS TAG_PII_CLASSIFICATION
    ALLOWED_VALUES 'PUBLIC', 'INTERNAL', 'CONFIDENTIAL', 'RESTRICTED_PII'
    COMMENT = 'Klasifikasi sensitivitas data sesuai kebijakan keamanan.';

CREATE TAG IF NOT EXISTS TAG_ENVIRONMENT
    ALLOWED_VALUES 'DEV', 'STG', 'PRD'
    COMMENT = 'Environment data platform.';

CREATE TAG IF NOT EXISTS TAG_COST_CENTER
    COMMENT = 'Cost center untuk chargeback/showback FinOps.';

-- 4.2 Dynamic Data Masking Policies
CREATE MASKING POLICY IF NOT EXISTS MP_MASK_PII_NAME AS (val STRING)
RETURNS STRING ->
    CASE
        WHEN CURRENT_ROLE() IN ('ACCOUNTADMIN', 'RL_DATA_PLATFORM_OWNER', 'RL_DATA_STEWARD') THEN val
        WHEN CURRENT_ROLE() IN ('RL_DATA_ENGINEER', 'RL_DATA_SCIENTIST') THEN CONCAT(LEFT(val, 2), '***')
        ELSE '***REDACTED***'
    END
    COMMENT = 'Masking untuk nama operator/karyawan (PII).';

CREATE MASKING POLICY IF NOT EXISTS MP_MASK_EMPLOYEE_ID AS (val STRING)
RETURNS STRING ->
    CASE
        WHEN CURRENT_ROLE() IN ('ACCOUNTADMIN', 'RL_DATA_PLATFORM_OWNER', 'RL_DATA_STEWARD') THEN val
        ELSE CONCAT('EMP-', RIGHT(SHA2(val), 6))
    END
    COMMENT = 'Pseudonymization ID karyawan menggunakan SHA2.';

CREATE MASKING POLICY IF NOT EXISTS MP_MASK_COST_AMOUNT AS (val NUMBER(18,2))
RETURNS NUMBER(18,2) ->
    CASE
        WHEN CURRENT_ROLE() IN ('ACCOUNTADMIN', 'RL_DATA_PLATFORM_OWNER', 'RL_ANALYST_BI') THEN val
        WHEN CURRENT_ROLE() IN ('RL_DATA_ENGINEER', 'RL_READONLY_OPS') THEN ROUND(val, -2)
        ELSE NULL
    END
    COMMENT = 'Masking nilai biaya/uang: dibulatkan ratusan untuk engineer, NULL untuk role umum.';

-- 4.3 Row Access Policy (Simulasi pemisahan akses berdasarkan SITE)
CREATE TABLE IF NOT EXISTS SCH_GOVERNANCE.MAP_ROLE_SITE_ACCESS (
    ROLE_NAME VARCHAR(100) NOT NULL,
    SITE_CODE VARCHAR(50)  NOT NULL,
    CREATED_AT TIMESTAMP_TZ DEFAULT CONVERT_TIMEZONE('Asia/Makassar', CURRENT_TIMESTAMP())
) COMMENT = 'Mapping entitlement akses baris berdasarkan kode site.';

INSERT INTO SCH_GOVERNANCE.MAP_ROLE_SITE_ACCESS (ROLE_NAME, SITE_CODE)
SELECT * FROM VALUES
    ('ACCOUNTADMIN',            'ALL'),
    ('RL_DATA_PLATFORM_OWNER',  'ALL'),
    ('RL_INGESTION_LENSADATA',  'ALL'),
    ('RL_DATA_ENGINEER',        'ALL'),
    ('RL_DBT_TRANSFORMER',      'ALL'),
    ('RL_ANALYST_BI',           'BATU HIJAU'),
    ('RL_DATA_SCIENTIST',       'BATU HIJAU'),
    ('RL_VALUE_CHAIN_READ',     'BATU HIJAU')
WHERE NOT EXISTS (SELECT 1 FROM SCH_GOVERNANCE.MAP_ROLE_SITE_ACCESS);

CREATE ROW ACCESS POLICY IF NOT EXISTS RAP_BY_SITE AS (site_val STRING)
RETURNS BOOLEAN ->
    EXISTS (
        SELECT 1
        FROM DEV_ENT_AMMAN_DATA.SCH_GOVERNANCE.MAP_ROLE_SITE_ACCESS m
        WHERE m.ROLE_NAME = CURRENT_ROLE()
          AND (m.SITE_CODE = 'ALL' OR m.SITE_CODE = UPPER(COALESCE(site_val, 'BATU HIJAU')))
    )
    COMMENT = 'Membatasi baris berdasarkan kolom SITE sesuai mapping role.';

-- 4.4 Aggregation Policy (Privacy-safe query minimal 5 baris)
-- Catatan: Membutuhkan Snowflake Enterprise Edition atau lebih tinggi
CREATE AGGREGATION POLICY IF NOT EXISTS AP_MIN_GROUP_5 AS ()
RETURNS AGGREGATION_CONSTRAINT ->
    CASE
        WHEN CURRENT_ROLE() IN ('ACCOUNTADMIN', 'RL_DATA_PLATFORM_OWNER', 'RL_INGESTION_LENSADATA')
            THEN NO_AGGREGATION_CONSTRAINT()
        ELSE AGGREGATION_CONSTRAINT(MIN_GROUP_SIZE => 5)
    END
    COMMENT = 'Mencegah identifikasi individu pada query analitik (min group size 5).';

-- 4.5 Password & Session Policy (Enterprise Baseline — Schema-Level Objects)
USE ROLE ACCOUNTADMIN;

CREATE PASSWORD POLICY IF NOT EXISTS DEV_ENT_AMMAN_DATA.SCH_GOVERNANCE.PP_CORPORATE_STD
    PASSWORD_MIN_LENGTH           = 14
    PASSWORD_MAX_LENGTH           = 256
    PASSWORD_MIN_UPPER_CASE_CHARS = 1
    PASSWORD_MIN_LOWER_CASE_CHARS = 1
    PASSWORD_MIN_NUMERIC_CHARS    = 1
    PASSWORD_MIN_SPECIAL_CHARS    = 1
    PASSWORD_MIN_AGE_DAYS         = 0
    PASSWORD_MAX_AGE_DAYS         = 90
    PASSWORD_MAX_RETRIES          = 5
    PASSWORD_LOCKOUT_TIME_MINS    = 30
    PASSWORD_HISTORY              = 5
    COMMENT                       = 'Kebijakan password standar corporate.';

CREATE SESSION POLICY IF NOT EXISTS DEV_ENT_AMMAN_DATA.SCH_GOVERNANCE.SP_CORPORATE_STD
    SESSION_IDLE_TIMEOUT_MINS     = 60
    SESSION_UI_IDLE_TIMEOUT_MINS  = 30
    COMMENT                       = 'Session timeout standar corporate.';

-- Opsional: Terapkan ke akun atau user tertentu saja agar tidak mengunci sesi trial
-- ALTER USER SVC_LENSADATA_INGEST SET SESSION POLICY DEV_ENT_AMMAN_DATA.SCH_GOVERNANCE.SP_CORPORATE_STD;


-- ============================================================================
-- SECTION 5: FILE FORMATS & NAMED INTERNAL STAGES
-- Role: SYSADMIN
-- ============================================================================
USE ROLE SYSADMIN;
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_BRONZE;

CREATE FILE FORMAT IF NOT EXISTS FF_CSV_STD
    TYPE = CSV
    SKIP_HEADER = 1
    FIELD_OPTIONALLY_ENCLOSED_BY = '"'
    NULL_IF = ('', 'NULL', 'null', 'N/A')
    EMPTY_FIELD_AS_NULL = TRUE
    COMMENT = 'Format CSV standar dengan header.';

CREATE FILE FORMAT IF NOT EXISTS FF_JSON_STD
    TYPE = JSON
    STRIP_OUTER_ARRAY = TRUE
    IGNORE_UTF8_ERRORS = TRUE
    COMMENT = 'Format JSON untuk payload IoT, sensor, dan ekstraksi dokumen.';

CREATE FILE FORMAT IF NOT EXISTS FF_PARQUET_STD
    TYPE = PARQUET
    COMPRESSION = SNAPPY
    COMMENT = 'Format Parquet standar data lakehouse.';

CREATE STAGE IF NOT EXISTS STG_RAW_LANDING
    FILE_FORMAT = FF_PARQUET_STD
    DIRECTORY = (ENABLE = TRUE)
    COMMENT = 'Internal stage landing zone untuk file mentah Parquet/CSV/JSON.';

CREATE STAGE IF NOT EXISTS STG_ROAD_DXF_REF
    FILE_FORMAT = FF_CSV_STD
    DIRECTORY = (ENABLE = TRUE)
    COMMENT = 'Internal stage referensi segmen jalan tambang & survey DXF.';

CREATE STAGE IF NOT EXISTS STG_AI_DOCUMENTS
    DIRECTORY = (ENABLE = TRUE)
    COMMENT = 'Internal stage dokumen PDF/gambar untuk pipeline ekstraksi AI/Cortex.';


-- ============================================================================
-- SECTION 6: SCH_BRONZE & SCH_APPLICATION (RAW TABLES + SYNTHETIC SEED DATA)
-- Role: SYSADMIN
-- ============================================================================
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_BRONZE;

-- 6.1 Master Equipment (Jigsaw / Asset Health / AMT)
CREATE OR REPLACE TABLE STG_EQUIPMENT (
    ID              NUMBER(38,0)  COMMENT 'ID lokal Jigsaw.',
    EQUIPMENT_CODE  VARCHAR(50)   COMMENT 'Kode unit truk, misal HT047.',
    CREATED_AT      TIMESTAMP_TZ  COMMENT 'Waktu dibuat di Jigsaw (UTC).',
    DELETED_AT      TIMESTAMP_TZ  COMMENT 'Waktu soft-delete di Jigsaw.',
    _SNOWFLAKE_INSERTED_AT TIMESTAMP_TZ DEFAULT CONVERT_TIMEZONE('Asia/Makassar', CURRENT_TIMESTAMP())
) COMMENT = 'Raw equipment master dari Jigsaw dispatch system.';

INSERT INTO STG_EQUIPMENT (ID, EQUIPMENT_CODE, CREATED_AT, DELETED_AT)
SELECT
    SEQ4() + 1001,
    'HT' || LPAD((SEQ4() + 1)::VARCHAR, 3, '0'),
    DATEADD('day', -UNIFORM(300, 3000, RANDOM()), CURRENT_TIMESTAMP()),
    IFF(SEQ4() = 24, DATEADD('day', -30, CURRENT_TIMESTAMP()), NULL)
FROM TABLE(GENERATOR(ROWCOUNT => 25));

CREATE OR REPLACE TABLE EQT (
    ID              NUMBER(38,0)  COMMENT 'ID lokal Asset Health / MORS.',
    EQT_CODE        VARCHAR(50)   COMMENT 'Kode unit truk.',
    FLEET_NAME      VARCHAR(100)  COMMENT 'Nama fleet.',
    MODEL_NAME      VARCHAR(50)   COMMENT 'Model alat.',
    _SNOWFLAKE_UPDATED_AT TIMESTAMP_TZ DEFAULT CONVERT_TIMEZONE('Asia/Makassar', CURRENT_TIMESTAMP())
) COMMENT = 'Raw equipment master dari Asset Health (MORS).';

INSERT INTO EQT (ID, EQT_CODE, FLEET_NAME, MODEL_NAME)
SELECT
    SEQ4() + 2001,
    'HT' || LPAD((SEQ4() + 1)::VARCHAR, 3, '0'),
    CASE WHEN MOD(SEQ4(), 3) = 0 THEN 'HAUL_793C_FLEET'
         WHEN MOD(SEQ4(), 3) = 1 THEN 'HAUL_793D_FLEET'
         ELSE 'HAUL_793F_FLEET' END,
    CASE WHEN MOD(SEQ4(), 3) = 0 THEN '793C'
         WHEN MOD(SEQ4(), 3) = 1 THEN '793D'
         ELSE '793F' END
FROM TABLE(GENERATOR(ROWCOUNT => 25));

CREATE OR REPLACE TABLE AMT_EQUIPMENT_DETAILS (
    EQUIPMENTKEY    NUMBER(38,0),
    EQUIPMENTCODE   VARCHAR(50),
    SERIALNUMBER    VARCHAR(100),
    EQPDESCRIPTION  VARCHAR(255),
    EQPYEAR         NUMBER(4,0),
    MODEL           VARCHAR(50),
    MANUFACTURER    VARCHAR(100),
    EQPGROUP        VARCHAR(100),
    EQPCLASS        VARCHAR(100),
    BRANCH          VARCHAR(100),
    SITE            VARCHAR(50),
    EQPCOSTCENTRE   VARCHAR(50),
    TERMINATED      BOOLEAN,
    TERMINATEDDATE  TIMESTAMP_TZ,
    UPDATE_ON       TIMESTAMP_TZ
) COMMENT = 'Raw equipment master dari AMT Asset Management.';

INSERT INTO AMT_EQUIPMENT_DETAILS
SELECT
    SEQ4() + 50001,
    'HT' || LPAD((SEQ4() + 1)::VARCHAR, 3, '0'),
    'CAT793SN' || LPAD((SEQ4() + 100)::VARCHAR, 5, '0'),
    'HAUL TRUCK:CATERPILLAR:' || CASE WHEN MOD(SEQ4(), 3) = 0 THEN '793C' WHEN MOD(SEQ4(), 3) = 1 THEN '793D' ELSE '793F' END,
    2016 + MOD(SEQ4(), 9),
    CASE WHEN MOD(SEQ4(), 3) = 0 THEN '793C' WHEN MOD(SEQ4(), 3) = 1 THEN '793D' ELSE '793F' END,
    'CATERPILLAR',
    'HAUL TRUCK',
    'MINE HAUL TRUCK',
    'AMNT- MINING - BATU HIJAU',
    'BATU HIJAU',
    '10023456' || LPAD(MOD(SEQ4(), 99)::VARCHAR, 2, '0') || ' - HAUL OPS',
    (SEQ4() = 24),
    IFF(SEQ4() = 24, DATEADD('day', -25, CURRENT_TIMESTAMP()), NULL),
    DATEADD('hour', -UNIFORM(1, 240, RANDOM()), CURRENT_TIMESTAMP())
FROM TABLE(GENERATOR(ROWCOUNT => 25));

-- 6.2 Raw Haul Cycles (Jigsaw)
CREATE OR REPLACE TABLE STG_HAUL_CYCLE (
    ID               NUMBER(38,0),
    TIME_FULL        TIMESTAMP_TZ,
    TIME_EMPTY       TIMESTAMP_TZ,
    SHIFT_DATE       DATE,
    TRUCK_NAME       VARCHAR(50),
    SHOVEL_ID        VARCHAR(50),
    LOAD_LOCATION_ID NUMBER(38,0),
    DUMP_LOCATION_ID NUMBER(38,0),
    BENCH            VARCHAR(50),
    MATERIAL         VARCHAR(50),
    TONS             NUMBER(12,2),
    DISTANCE         NUMBER(12,2),
    UPDATE_ON        TIMESTAMP_TZ
) COMMENT = 'Raw transaksi siklus angkut (haul cycle) dari Jigsaw.';

INSERT INTO STG_HAUL_CYCLE
SELECT
    SEQ4() + 1,
    DATEADD('minute', -(SEQ4() * 7 + 35), CURRENT_TIMESTAMP()),
    DATEADD('minute', -(SEQ4() * 7 + 12), CURRENT_TIMESTAMP()),
    DATEADD('day', -MOD(SEQ4(), 30), CURRENT_DATE()),
    'HT' || LPAD((MOD(SEQ4(), 24) + 1)::VARCHAR, 3, '0'),
    'SHV' || LPAD((MOD(SEQ4(), 6) + 1)::VARCHAR, 2, '0'),
    100 + MOD(SEQ4(), 8),
    200 + MOD(SEQ4(), 6),
    'BENCH-' || (120 + MOD(SEQ4(), 10) * 15)::VARCHAR,
    CASE MOD(SEQ4(), 5)
        WHEN 0 THEN 'High Grade'
        WHEN 1 THEN 'Med Grade'
        WHEN 2 THEN 'Low Grade'
        WHEN 3 THEN 'Sub Grade'
        ELSE 'Waste'
    END,
    ROUND(210 + UNIFORM(-20, 35, RANDOM()), 2),
    ROUND(1.8 + UNIFORM(0, 62, RANDOM()) / 10.0, 2),
    CURRENT_TIMESTAMP()
FROM TABLE(GENERATOR(ROWCOUNT => 2500));

-- 6.3 Raw Maintenance Events (AMT Shiftlog)
CREATE OR REPLACE TABLE AMT_DBO_SHIFTLOG_EVENTS_V (
    EVENTID              NUMBER(38,0),
    TASKID               NUMBER(38,0),
    EQUIPMENTCODE        VARCHAR(50),
    EVENTSTATUS          VARCHAR(10),
    EVENTPRIORITY        VARCHAR(20),
    ACTUALDOWNTIME       TIMESTAMP_TZ,
    ACTUALUPTIME         TIMESTAMP_TZ,
    ACTUALDOWNHOURS      NUMBER(10,2),
    PLANNEDDOWNHOURS     NUMBER(10,2),
    RESPONSIBILITY       VARCHAR(50),
    COMPONENTCODE        VARCHAR(50),
    WORKORDERNUMBER      VARCHAR(50),
    COST                 NUMBER(18,2),
    MODEL                VARCHAR(50),
    SITE                 VARCHAR(50),
    UPDATE_ON            TIMESTAMP_TZ
) COMMENT = 'Raw event maintenance/downtime truk dari AMT Shiftlog.';

INSERT INTO AMT_DBO_SHIFTLOG_EVENTS_V
SELECT
    SEQ4() + 90001,
    SEQ4() + 30001,
    'HT' || LPAD((MOD(SEQ4(), 25) + 1)::VARCHAR, 3, '0'),
    CASE MOD(SEQ4(), 5) WHEN 0 THEN 'C' WHEN 1 THEN 'IP' WHEN 2 THEN 'YTS' WHEN 3 THEN 'A' ELSE 'DF' END,
    CASE MOD(SEQ4(), 4) WHEN 0 THEN 'Urgent' WHEN 1 THEN 'High' WHEN 2 THEN 'Medium' ELSE 'Low' END,
    DATEADD('hour', -UNIFORM(12, 720, RANDOM()), CURRENT_TIMESTAMP()),
    DATEADD('hour', -UNIFORM(1, 11, RANDOM()), CURRENT_TIMESTAMP()),
    ROUND(UNIFORM(1, 18, RANDOM()) + UNIFORM(0, 99, RANDOM()) / 100.0, 2),
    ROUND(UNIFORM(1, 12, RANDOM()), 2),
    CASE MOD(SEQ4(), 3) WHEN 0 THEN 'MAINTENANCE' WHEN 1 THEN 'OPERATIONS' ELSE 'TYRE' END,
    CASE MOD(SEQ4(), 5) WHEN 0 THEN 'ENG-01' WHEN 1 THEN 'TRN-02' WHEN 2 THEN 'HYD-03' WHEN 3 THEN 'BRK-04' ELSE 'ELC-05' END,
    'WO-2026-' || LPAD((SEQ4() + 1)::VARCHAR, 5, '0'),
    ROUND(UNIFORM(500, 48000, RANDOM()) + UNIFORM(0, 99, RANDOM()) / 100.0, 2),
    CASE MOD(SEQ4(), 3) WHEN 0 THEN '793C' WHEN 1 THEN '793D' ELSE '793F' END,
    'BATU HIJAU',
    CURRENT_TIMESTAMP()
FROM TABLE(GENERATOR(ROWCOUNT => 300));

-- 6.4 Raw Fuel Transactions (SAP MATDOC / MB51)
CREATE OR REPLACE TABLE SAP_MATDOC (
    MATERIAL_DOCUMENT_YEAR NUMBER(4,0),
    MATERIAL_DOCUMENT_ID   VARCHAR(20),
    MATERIAL_DOCUMENT_ITEM NUMBER(4,0),
    TRUCK_CODE             VARCHAR(50),
    MATERIAL_CODE          VARCHAR(40),
    PLANT_CODE             VARCHAR(10),
    STORAGE_LOCATION_CODE  VARCHAR(10),
    COST_CENTER_CODE       VARCHAR(20),
    MOVEMENT_TYPE          VARCHAR(10),
    POSTING_DATE           DATE,
    QUANTITY               NUMBER(14,3),
    BASE_UNIT_OF_MEASURE   VARCHAR(10),
    AMOUNT_LOCAL_CURRENCY  NUMBER(18,2),
    CURRENCY_CODE          VARCHAR(10),
    DEBIT_CREDIT_IND       VARCHAR(1),
    UPDATEON               TIMESTAMP_TZ
) COMMENT = 'Raw pergerakan material bahan bakar dari SAP MB51/MATDOC.';

INSERT INTO SAP_MATDOC
SELECT
    2026,
    '5000' || LPAD((SEQ4() + 1)::VARCHAR, 6, '0'),
    1,
    'HT' || LPAD((MOD(SEQ4(), 24) + 1)::VARCHAR, 3, '0'),
    'FUEL-HSD-B35',
    'BH01',
    'FS0' || (MOD(SEQ4(), 6) + 1)::VARCHAR,
    '1002345601',
    IFF(MOD(SEQ4(), 20) = 0, '262', '261'),
    DATEADD('day', -MOD(SEQ4(), 30), CURRENT_DATE()),
    ROUND(UNIFORM(400, 1800, RANDOM()) + UNIFORM(0, 9, RANDOM()) / 10.0, 3),
    'L',
    ROUND(UNIFORM(6000000, 26000000, RANDOM()), 2),
    'IDR',
    IFF(MOD(SEQ4(), 20) = 0, 'S', 'H'),
    CURRENT_TIMESTAMP()
FROM TABLE(GENERATOR(ROWCOUNT => 600));

CREATE OR REPLACE TABLE SAP_MAKT (
    MATERIAL_CODE        VARCHAR(40),
    MATERIAL_DESCRIPTION VARCHAR(255),
    LANGUAGE_KEY         VARCHAR(2)
) COMMENT = 'Master deskripsi material SAP.';

INSERT INTO SAP_MAKT VALUES
    ('FUEL-HSD-B35', 'High Speed Diesel Biosolar B35', 'EN'),
    ('FUEL-HSD-B0',  'High Speed Diesel Pure B0', 'EN');

-- 6.5 Raw GPS & Sensor IoT (untuk demonstrasi ASOF JOIN & High-Frequency IoT)
CREATE OR REPLACE TABLE STG_SHIFT_GPS (
    EQUIPMENT_ID VARCHAR(50),
    TIMESTAMP    TIMESTAMP_TZ,
    LATITUDES    FLOAT,
    LONGITUDES   FLOAT,
    ELEVATIONS   FLOAT,
    HEADINGS     FLOAT,
    QUALITIES    NUMBER(4,0),
    SPEEDS       FLOAT,
    SATELLITES   NUMBER(4,0)
) COMMENT = 'Raw GPS per detik dari unit tambang.';

INSERT INTO STG_SHIFT_GPS
SELECT
    'HT' || LPAD((MOD(SEQ4(), 10) + 1)::VARCHAR, 3, '0'),
    DATEADD('second', -SEQ4() * 5, CURRENT_TIMESTAMP()),
    -8.9650 + (UNIFORM(-200, 200, RANDOM()) / 10000.0),
    116.8650 + (UNIFORM(-200, 200, RANDOM()) / 10000.0),
    250 + UNIFORM(-120, 220, RANDOM()),
    UNIFORM(0, 359, RANDOM()),
    UNIFORM(1, 5, RANDOM()),
    ROUND(UNIFORM(0, 58, RANDOM()) + UNIFORM(0, 9, RANDOM()) / 10.0, 1),
    UNIFORM(6, 16, RANDOM())
FROM TABLE(GENERATOR(ROWCOUNT => 2000));

-- 6.6 Raw Semi-Structured JSON (SCH_APPLICATION)
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_APPLICATION;

CREATE OR REPLACE TABLE FILE_EXTRACTION_RUN (
    RUN_ID      VARCHAR(64) PRIMARY KEY,
    SOURCE_FILE VARCHAR(255),
    MODEL_USED  VARCHAR(100),
    STATUS      VARCHAR(30),
    STARTED_AT  TIMESTAMP_TZ,
    FINISHED_AT TIMESTAMP_TZ
) COMMENT = 'Metadata eksekusi ekstraksi dokumen menggunakan AI/LLM.';

INSERT INTO FILE_EXTRACTION_RUN VALUES
    ('RUN-20261228-001', 'daily_mine_plan_20261228.pdf', 'cortex-llama3.3-70b', 'COMPLETED', DATEADD('minute', -45, CURRENT_TIMESTAMP()), DATEADD('minute', -42, CURRENT_TIMESTAMP())),
    ('RUN-20261228-002', 'cclas_assay_batch_441.pdf',    'cortex-mistral-large', 'COMPLETED', DATEADD('minute', -20, CURRENT_TIMESTAMP()), DATEADD('minute', -18, CURRENT_TIMESTAMP()));

CREATE OR REPLACE TABLE FILE_EXTRACTION_CHUNK (
    CHUNK_ID    VARCHAR(64) PRIMARY KEY,
    RUN_ID      VARCHAR(64) REFERENCES FILE_EXTRACTION_RUN(RUN_ID),
    PAGE_NO     NUMBER(6,0),
    RESULT      VARIANT COMMENT 'Payload JSON hasil ekstraksi terstruktur.',
    CREATED_AT  TIMESTAMP_TZ DEFAULT CONVERT_TIMEZONE('Asia/Makassar', CURRENT_TIMESTAMP())
) COMMENT = 'Chunk JSON semi-terstruktur (VARIANT) dari ekstraksi dokumen.';

INSERT INTO FILE_EXTRACTION_CHUNK (CHUNK_ID, RUN_ID, PAGE_NO, RESULT)
SELECT
    'CHK-001', 'RUN-20261228-001', 1,
    PARSE_JSON('{"shift":"DAY","target_tonnes":185000,"active_trucks":24,"areas":[{"zone":"PIT_EAST","target":95000},{"zone":"PIT_WEST","target":90000}],"warnings":["Rain forecast 15:00 WITA"]}')
UNION ALL
SELECT
    'CHK-002', 'RUN-20261228-002', 1,
    PARSE_JSON('{"lab":"CCLAS","batch":"441","samples":[{"sample_id":"SMP-901","cu_pct":0.64,"au_gpt":0.38,"ag_gpt":2.1},{"sample_id":"SMP-902","cu_pct":0.52,"au_gpt":0.29,"ag_gpt":1.8}]}');


-- ============================================================================
-- SECTION 7: SCH_SILVER (MIRROR MODEL DBT + CONSTRAINTS + CLUSTERING + TAGS)
-- Role: SYSADMIN
-- ============================================================================
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_SILVER;

-- 7.1 Dimensi SCD2: TBL_DP_EQUIPMENTS_HAULAGE
CREATE OR REPLACE TABLE TBL_DP_EQUIPMENTS_HAULAGE (
    EQUIPMENT_SK         VARCHAR(64)  NOT NULL COMMENT 'Surrogate key MD5(equipment_id || valid_from).',
    EQUIPMENT_ID         VARCHAR(50)  NOT NULL COMMENT 'Kode bisnis truk, misal HT047.',
    JIGSAW_EQUIPMENT_ID  NUMBER(38,0),
    MORS_EQUIPMENT_ID    NUMBER(38,0),
    AMT_EQUIPMENT_ID     NUMBER(38,0),
    IS_IN_AMT            BOOLEAN,
    IS_IN_ASSET_HEALTH   BOOLEAN,
    SERIAL_NUMBER        VARCHAR(100),
    EQUIPMENT_DESCRIPTION VARCHAR(255),
    EQUIPMENT_YEAR       NUMBER(4,0),
    EQUIPMENT_MODEL      VARCHAR(50),
    EQUIPMENT_TYPE       VARCHAR(100),
    EQUIPMENT_CLASS      VARCHAR(100),
    MODEL_FAMILY         VARCHAR(100),
    MANUFACTURER         VARCHAR(100),
    BRANCH               VARCHAR(100),
    SITE                 VARCHAR(50),
    FLEET_NAME           VARCHAR(100),
    COST_CENTRE_ID       VARCHAR(10),
    IS_DELETED           BOOLEAN,
    STATUS               VARCHAR(30),
    IS_CURRENT           BOOLEAN,
    VALID_FROM           TIMESTAMP_TZ,
    VALID_TO             TIMESTAMP_TZ,
    VERSION_CHANGED_AT   TIMESTAMP_TZ,
    ROW_HASH             NUMBER(38,0),
    CONSTRAINT PK_TBL_DP_EQUIPMENTS_HAULAGE PRIMARY KEY (EQUIPMENT_SK)
)
CLUSTER BY (SITE, EQUIPMENT_MODEL, IS_CURRENT)
COMMENT = 'Haul truck master SCD Type 2. Gabungan Jigsaw STG_EQUIPMENT, Asset Health EQT, dan AMT_EQUIPMENT_DETAILS.';

INSERT INTO TBL_DP_EQUIPMENTS_HAULAGE
SELECT
    MD5(s.EQUIPMENT_CODE || '|' || s.CREATED_AT::VARCHAR),
    s.EQUIPMENT_CODE,
    s.ID,
    e.ID,
    a.EQUIPMENTKEY,
    (a.EQUIPMENTKEY IS NOT NULL),
    (e.ID IS NOT NULL),
    a.SERIALNUMBER,
    a.EQPDESCRIPTION,
    a.EQPYEAR,
    a.MODEL,
    CONCAT('CAT ', a.MODEL),
    a.EQPCLASS,
    a.EQPGROUP,
    a.MANUFACTURER,
    a.BRANCH,
    a.SITE,
    e.FLEET_NAME,
    LEFT(a.EQPCOSTCENTRE, 10),
    (s.DELETED_AT IS NOT NULL),
    IFF(a.TERMINATED, 'DECOMMISSIONED', 'ACTIVE'),
    (s.DELETED_AT IS NULL),
    s.CREATED_AT,
    s.DELETED_AT,
    a.UPDATE_ON,
    HASH(a.EQPDESCRIPTION, a.EQPYEAR, a.MODEL, a.SITE, a.TERMINATED)
FROM SCH_BRONZE.STG_EQUIPMENT s
LEFT JOIN SCH_BRONZE.EQT e                   ON e.EQT_CODE = s.EQUIPMENT_CODE
LEFT JOIN SCH_BRONZE.AMT_EQUIPMENT_DETAILS a ON a.EQUIPMENTCODE = s.EQUIPMENT_CODE;

-- 7.2 Dimensi SCD2: TBL_DP_OPERATOR_EMPLOYEE (Contoh Masking Policy PII)
CREATE OR REPLACE TABLE TBL_DP_OPERATOR_EMPLOYEE (
    EMPLOYEE_SK        VARCHAR(64) NOT NULL,
    MASTER_WORKER_ID   NUMBER(38,0),
    EMPLOYEE_ID        VARCHAR(8)  NOT NULL COMMENT 'ID karyawan 8 digit (PII).',
    AH_NAME            VARCHAR(150) COMMENT 'Nama di Asset Health (dilindungi Masking Policy).',
    JIGSAW_NAME        VARCHAR(150),
    AMT_NAME           VARCHAR(150),
    SITE               VARCHAR(50),
    IS_CURRENT         BOOLEAN,
    VALID_FROM         TIMESTAMP_TZ,
    VALID_TO           TIMESTAMP_TZ,
    UPDATE_ON          TIMESTAMP_TZ,
    CONSTRAINT PK_TBL_DP_OPERATOR_EMPLOYEE PRIMARY KEY (EMPLOYEE_SK)
)
COMMENT = 'Operator & employee master SCD Type 2 dengan kolom PII ter-masking.';

INSERT INTO TBL_DP_OPERATOR_EMPLOYEE
SELECT
    MD5('EMP' || LPAD((SEQ4() + 1)::VARCHAR, 5, '0')),
    SEQ4() + 1,
    LPAD((10000000 + SEQ4())::VARCHAR, 8, '0'),
    'Operator ' || CASE MOD(SEQ4(), 6) WHEN 0 THEN 'Budi Santoso' WHEN 1 THEN 'Agus Wijaya' WHEN 2 THEN 'Dedi Kurniawan' WHEN 3 THEN 'Rudi Hartono' WHEN 4 THEN 'Siti Aminah' ELSE 'Andi Pratama' END,
    'OP-' || (SEQ4() + 1)::VARCHAR,
    'AMT-OP-' || (SEQ4() + 1)::VARCHAR,
    'BATU HIJAU',
    TRUE,
    DATEADD('day', -500, CURRENT_TIMESTAMP()),
    NULL,
    CURRENT_TIMESTAMP()
FROM TABLE(GENERATOR(ROWCOUNT => 40));

-- 7.3 Reference Geospatial: TBL_DP_ROAD_SEGMENT_REF (Tipe Data GEOGRAPHY)
CREATE OR REPLACE TABLE TBL_DP_ROAD_SEGMENT_REF (
    SEGMENT            VARCHAR(50) NOT NULL PRIMARY KEY,
    FROM_POINT         VARCHAR(50),
    TO_POINT           VARCHAR(50),
    LENGTH_M           NUMBER(10,2),
    GRADE_PCT          NUMBER(6,2),
    HALF_WIDTH_M       NUMBER(6,2),
    WKT                VARCHAR(500),
    POLYGON            GEOGRAPHY COMMENT 'Geometri polygon segmen jalan tambang (WGS84).'
)
COMMENT = 'Referensi segmen jalan tambang dengan tipe data native GEOGRAPHY Snowflake.';

INSERT INTO TBL_DP_ROAD_SEGMENT_REF
SELECT
    'SEG-001', 'PIT_EAST_A', 'DUMP_NORTH', 1240.5, 8.2, 18.0,
    'POLYGON((116.860 -8.970, 116.862 -8.970, 116.862 -8.968, 116.860 -8.968, 116.860 -8.970))',
    TO_GEOGRAPHY('POLYGON((116.860 -8.970, 116.862 -8.970, 116.862 -8.968, 116.860 -8.968, 116.860 -8.970))')
UNION ALL
SELECT
    'SEG-002', 'PIT_WEST_B', 'CRUSHER_01', 2180.0, 6.5, 20.0,
    'POLYGON((116.855 -8.965, 116.858 -8.965, 116.858 -8.962, 116.855 -8.962, 116.855 -8.965))',
    TO_GEOGRAPHY('POLYGON((116.855 -8.965, 116.858 -8.965, 116.858 -8.962, 116.855 -8.962, 116.855 -8.965))')
UNION ALL
SELECT
    'SEG-003', 'CRUSHER_01', 'STOCKPILE_LG', 890.0, -2.1, 16.0,
    'POLYGON((116.858 -8.962, 116.861 -8.962, 116.861 -8.960, 116.858 -8.960, 116.858 -8.962))',
    TO_GEOGRAPHY('POLYGON((116.858 -8.962, 116.861 -8.962, 116.861 -8.960, 116.858 -8.960, 116.858 -8.962))');

-- 7.4 TRANSIENT Fact Table: TBL_DP_F_OPERATION_HAUL
CREATE OR REPLACE TRANSIENT TABLE TBL_DP_F_OPERATION_HAUL (
    ID               NUMBER(38,0) NOT NULL PRIMARY KEY,
    TIME_FULL        TIMESTAMP_TZ,
    TIME_EMPTY       TIMESTAMP_TZ,
    CYCLE_MIN        NUMBER(10,2),
    SHIFT_DATE       DATE,
    TRUCK_NAME       VARCHAR(50),
    SHOVEL_ID        VARCHAR(50),
    LOAD_LOCATION_ID NUMBER(38,0),
    DUMP_LOCATION_ID NUMBER(38,0),
    BENCH            VARCHAR(50),
    MATERIAL         VARCHAR(50),
    TONS             NUMBER(12,2),
    DISTANCE         NUMBER(12,2),
    SITE             VARCHAR(50) DEFAULT 'BATU HIJAU',
    UPDATE_ON        TIMESTAMP_TZ
)
CLUSTER BY (SHIFT_DATE, TRUCK_NAME)
COMMENT = 'Fakta operasi angkut harian (TRANSIENT, menghemat storage Fail-safe).';

INSERT INTO TBL_DP_F_OPERATION_HAUL
SELECT
    ID,
    TIME_FULL,
    TIME_EMPTY,
    DATEDIFF('second', TIME_FULL, TIME_EMPTY) / 60.0,
    SHIFT_DATE,
    TRUCK_NAME,
    SHOVEL_ID,
    LOAD_LOCATION_ID,
    DUMP_LOCATION_ID,
    BENCH,
    MATERIAL,
    TONS,
    DISTANCE,
    'BATU HIJAU',
    UPDATE_ON
FROM SCH_BRONZE.STG_HAUL_CYCLE;

-- 7.5 Fact Table: TBL_DP_F_OPERATION_MAINTENANCE
CREATE OR REPLACE TABLE TBL_DP_F_OPERATION_MAINTENANCE (
    ID                NUMBER(38,0) NOT NULL PRIMARY KEY,
    EVENTID           NUMBER(38,0),
    TASKID            NUMBER(38,0),
    TRUCK_CODE        VARCHAR(50),
    EVENTSTATUS       VARCHAR(10),
    EVENTPRIORITY     VARCHAR(20),
    ACTUALDOWNTIME    TIMESTAMP_TZ,
    ACTUALUPTIME      TIMESTAMP_TZ,
    ACTUALDOWNHOURS   NUMBER(10,2),
    PLANNEDDOWNHOURS  NUMBER(10,2),
    RESPONSIBILITY    VARCHAR(50),
    COMPONENTCODE     VARCHAR(50),
    WORKORDERNUMBER   VARCHAR(50),
    COST              NUMBER(18,2) COMMENT 'Biaya maintenance (dilindungi Masking Policy).',
    MODEL             VARCHAR(50),
    SITE              VARCHAR(50),
    UPDATE_ON         TIMESTAMP_TZ
)
CLUSTER BY (EVENTSTATUS, TRUCK_CODE)
COMMENT = 'Fakta event maintenance & downtime dari AMT Shiftlog.';

INSERT INTO TBL_DP_F_OPERATION_MAINTENANCE
SELECT
    EVENTID, EVENTID, TASKID, EQUIPMENTCODE, EVENTSTATUS, EVENTPRIORITY,
    ACTUALDOWNTIME, ACTUALUPTIME, ACTUALDOWNHOURS, PLANNEDDOWNHOURS,
    RESPONSIBILITY, COMPONENTCODE, WORKORDERNUMBER, COST, MODEL, SITE, UPDATE_ON
FROM SCH_BRONZE.AMT_DBO_SHIFTLOG_EVENTS_V;

-- 7.6 TRANSIENT Fact Table: TBL_DP_F_FUEL_VOLUME (SAP Signed Quantity)
CREATE OR REPLACE TRANSIENT TABLE TBL_DP_F_FUEL_VOLUME (
    MATERIAL_DOCUMENT_YEAR NUMBER(4,0),
    MATERIAL_DOCUMENT_ID   VARCHAR(20),
    MATERIAL_DOCUMENT_ITEM NUMBER(4,0),
    TRUCK_CODE             VARCHAR(50),
    MATERIAL_CODE          VARCHAR(40),
    MATERIAL_DESCRIPTION   VARCHAR(255),
    PLANT_CODE             VARCHAR(10),
    STORAGE_LOCATION_CODE  VARCHAR(10),
    COST_CENTER_CODE       VARCHAR(20),
    MOVEMENT_TYPE          VARCHAR(10),
    POSTING_DATE           DATE,
    QUANTITY_SIGNED        NUMBER(14,3),
    BASE_UNIT_OF_MEASURE   VARCHAR(10),
    AMOUNT_LOCAL_CURRENCY  NUMBER(18,2),
    CURRENCY_CODE          VARCHAR(10),
    DEBIT_CREDIT_IND       VARCHAR(1),
    UPDATEON               TIMESTAMP_TZ
)
CLUSTER BY (POSTING_DATE, TRUCK_CODE)
COMMENT = 'Fakta konsumsi bahan bakar dari SAP MB51/MATDOC dengan signed quantity.';

INSERT INTO TBL_DP_F_FUEL_VOLUME
SELECT
    m.MATERIAL_DOCUMENT_YEAR,
    m.MATERIAL_DOCUMENT_ID,
    m.MATERIAL_DOCUMENT_ITEM,
    m.TRUCK_CODE,
    m.MATERIAL_CODE,
    t.MATERIAL_DESCRIPTION,
    m.PLANT_CODE,
    m.STORAGE_LOCATION_CODE,
    m.COST_CENTER_CODE,
    m.MOVEMENT_TYPE,
    m.POSTING_DATE,
    IFF(m.DEBIT_CREDIT_IND = 'H', m.QUANTITY, -m.QUANTITY),
    m.BASE_UNIT_OF_MEASURE,
    m.AMOUNT_LOCAL_CURRENCY,
    m.CURRENCY_CODE,
    m.DEBIT_CREDIT_IND,
    m.UPDATEON
FROM SCH_BRONZE.SAP_MATDOC m
LEFT JOIN SCH_BRONZE.SAP_MAKT t ON t.MATERIAL_CODE = m.MATERIAL_CODE;

-- 7.7 Sensor + GPS ASOF JOIN Demo Table
CREATE OR REPLACE TRANSIENT TABLE TBL_DP_F_GPS_SEC AS
SELECT * FROM SCH_BRONZE.STG_SHIFT_GPS;

CREATE OR REPLACE TABLE TBL_DP_F_SENSOR_SNAPSHOT (
    EQUIPMENT_ID VARCHAR(50),
    TIMESTAMP    TIMESTAMP_TZ,
    PAYLOAD_T    NUMBER(10,2),
    ENG_FUEL_RATE NUMBER(10,2),
    GROUND_SPD   NUMBER(10,2)
) COMMENT = 'Sampel telemetri sensor 5-detikan untuk demonstrasi ASOF JOIN.';

INSERT INTO TBL_DP_F_SENSOR_SNAPSHOT
SELECT
    'HT' || LPAD((MOD(SEQ4(), 10) + 1)::VARCHAR, 3, '0'),
    DATEADD('second', -SEQ4() * 5 - 1, CURRENT_TIMESTAMP()),
    ROUND(205 + UNIFORM(-15, 30, RANDOM()), 2),
    ROUND(110 + UNIFORM(-20, 60, RANDOM()), 2),
    ROUND(UNIFORM(0, 55, RANDOM()), 1)
FROM TABLE(GENERATOR(ROWCOUNT => 800));

CREATE OR REPLACE TRANSIENT TABLE TBL_DP_F_SENSOR_GPS AS
SELECT
    s.EQUIPMENT_ID,
    s.TIMESTAMP      AS SENSOR_TIMESTAMP,
    g.TIMESTAMP      AS GPS_TIMESTAMP,
    s.PAYLOAD_T,
    s.ENG_FUEL_RATE,
    s.GROUND_SPD,
    g.LATITUDES,
    g.LONGITUDES,
    g.ELEVATIONS
FROM TBL_DP_F_SENSOR_SNAPSHOT s
ASOF JOIN TBL_DP_F_GPS_SEC g
    MATCH_CONDITION (s.TIMESTAMP >= g.TIMESTAMP)
    ON s.EQUIPMENT_ID = g.EQUIPMENT_ID;

-- 7.8 Flattened VARIANT View dari SCH_APPLICATION
CREATE OR REPLACE VIEW VW_EXTRACTED_ASSAY_SAMPLES AS
SELECT
    c.RUN_ID,
    r.SOURCE_FILE,
    c.RESULT:lab::STRING          AS LAB_NAME,
    c.RESULT:batch::STRING        AS BATCH_NO,
    f.value:sample_id::STRING     AS SAMPLE_ID,
    f.value:cu_pct::NUMBER(6,3)   AS CU_PCT,
    f.value:au_gpt::NUMBER(6,3)   AS AU_GPT,
    f.value:ag_gpt::NUMBER(6,3)   AS AG_GPT
FROM SCH_APPLICATION.FILE_EXTRACTION_CHUNK c
JOIN SCH_APPLICATION.FILE_EXTRACTION_RUN r ON r.RUN_ID = c.RUN_ID,
LATERAL FLATTEN(input => c.RESULT:samples) f
WHERE c.RESULT:samples IS NOT NULL;

-- 7.9 Pasang Tags & Policies pada SCH_SILVER
USE ROLE ACCOUNTADMIN;

ALTER TABLE SCH_SILVER.TBL_DP_EQUIPMENTS_HAULAGE SET TAG
    SCH_GOVERNANCE.TAG_DATA_PRODUCT  = 'DP01-F01',
    SCH_GOVERNANCE.TAG_DATA_DOMAIN   = 'Equipment & Haulage Operations',
    SCH_GOVERNANCE.TAG_DATA_OWNER    = 'data_platform',
    SCH_GOVERNANCE.TAG_SOURCE_SYSTEM = 'AMT',
    SCH_GOVERNANCE.TAG_ENVIRONMENT   = 'DEV';

ALTER TABLE SCH_SILVER.TBL_DP_F_OPERATION_HAUL SET TAG
    SCH_GOVERNANCE.TAG_DATA_PRODUCT  = 'DP01-F01',
    SCH_GOVERNANCE.TAG_DATA_DOMAIN   = 'Equipment & Haulage Operations',
    SCH_GOVERNANCE.TAG_DATA_OWNER    = 'data_platform',
    SCH_GOVERNANCE.TAG_SOURCE_SYSTEM = 'JIGSAW',
    SCH_GOVERNANCE.TAG_ENVIRONMENT   = 'DEV';

ALTER TABLE SCH_SILVER.TBL_DP_F_FUEL_VOLUME SET TAG
    SCH_GOVERNANCE.TAG_DATA_PRODUCT  = 'DP01-F02',
    SCH_GOVERNANCE.TAG_DATA_DOMAIN   = 'Fuel Measurement & Refueling',
    SCH_GOVERNANCE.TAG_DATA_OWNER    = 'data_platform',
    SCH_GOVERNANCE.TAG_SOURCE_SYSTEM = 'SAP',
    SCH_GOVERNANCE.TAG_ENVIRONMENT   = 'DEV';

ALTER TABLE SCH_SILVER.TBL_DP_OPERATOR_EMPLOYEE SET TAG
    SCH_GOVERNANCE.TAG_PII_CLASSIFICATION = 'RESTRICTED_PII',
    SCH_GOVERNANCE.TAG_DATA_DOMAIN        = 'Equipment & Haulage Operations',
    SCH_GOVERNANCE.TAG_ENVIRONMENT        = 'DEV';

-- Terapkan Masking Policies
ALTER TABLE SCH_SILVER.TBL_DP_OPERATOR_EMPLOYEE
    MODIFY COLUMN AH_NAME SET MASKING POLICY SCH_GOVERNANCE.MP_MASK_PII_NAME;
ALTER TABLE SCH_SILVER.TBL_DP_OPERATOR_EMPLOYEE
    MODIFY COLUMN EMPLOYEE_ID SET MASKING POLICY SCH_GOVERNANCE.MP_MASK_EMPLOYEE_ID;
ALTER TABLE SCH_SILVER.TBL_DP_F_OPERATION_MAINTENANCE
    MODIFY COLUMN COST SET MASKING POLICY SCH_GOVERNANCE.MP_MASK_COST_AMOUNT;

-- Terapkan Row Access Policy pada fakta operasi
ALTER TABLE SCH_SILVER.TBL_DP_F_OPERATION_HAUL
    ADD ROW ACCESS POLICY SCH_GOVERNANCE.RAP_BY_SITE ON (SITE);


-- ============================================================================
-- SECTION 8: SCH_GOLD (DYNAMIC TABLES, MATERIALIZED VIEWS, SECURE VIEWS)
-- Role: SYSADMIN
-- ============================================================================
-- Safety grant: jika Section 5-7 sempat dieksekusi sebagai ACCOUNTADMIN,
-- pastikan SYSADMIN tetap punya hak baca sebelum Dynamic Table dibuat/refresh.
USE ROLE ACCOUNTADMIN;
GRANT USAGE ON DATABASE DEV_ENT_AMMAN_DATA TO ROLE SYSADMIN;
GRANT USAGE ON ALL SCHEMAS IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE SYSADMIN;
GRANT SELECT ON ALL TABLES IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_BRONZE TO ROLE SYSADMIN;
GRANT SELECT ON ALL TABLES IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_APPLICATION TO ROLE SYSADMIN;
GRANT SELECT ON ALL TABLES IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_SILVER TO ROLE SYSADMIN;
GRANT SELECT ON ALL VIEWS IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_SILVER TO ROLE SYSADMIN;

USE ROLE SYSADMIN;
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOLD;

-- 8.1 Dynamic Table: KPI Haulage Harian (Auto-refresh incremental!)
CREATE OR REPLACE DYNAMIC TABLE DT_DAILY_HAULAGE_KPI
    TARGET_LAG = '15 minutes'
    WAREHOUSE  = WH_TRANSFORM_S
    COMMENT    = 'Dynamic Table KPI produksi angkut harian per truk dan material.'
AS
SELECT
    SHIFT_DATE,
    TRUCK_NAME,
    MATERIAL,
    COUNT(*)                AS TOTAL_CYCLES,
    ROUND(SUM(TONS), 2)     AS TOTAL_TONNES,
    ROUND(AVG(TONS), 2)     AS AVG_PAYLOAD_TONNES,
    ROUND(SUM(DISTANCE), 2) AS TOTAL_DISTANCE_KM,
    ROUND(AVG(CYCLE_MIN), 2) AS AVG_CYCLE_MIN
FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
GROUP BY SHIFT_DATE, TRUCK_NAME, MATERIAL;

-- 8.2 Dynamic Table: Efisiensi BBM per Truk
CREATE OR REPLACE DYNAMIC TABLE DT_FUEL_EFFICIENCY_BY_TRUCK
    TARGET_LAG = '30 minutes'
    WAREHOUSE  = WH_TRANSFORM_S
    COMMENT    = 'Dynamic Table rasio liter BBM terhadap tonase angkut per truk.'
AS
WITH haul AS (
    SELECT SHIFT_DATE, TRUCK_NAME, SUM(TONS) AS TOTAL_TONS, SUM(DISTANCE) AS TOTAL_KM
    FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
    GROUP BY SHIFT_DATE, TRUCK_NAME
),
fuel AS (
    SELECT POSTING_DATE, TRUCK_CODE, SUM(QUANTITY_SIGNED) AS TOTAL_LITERS
    FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_FUEL_VOLUME
    GROUP BY POSTING_DATE, TRUCK_CODE
)
SELECT
    h.SHIFT_DATE,
    h.TRUCK_NAME,
    ROUND(h.TOTAL_TONS, 2)                                      AS TOTAL_TONNES,
    ROUND(h.TOTAL_KM, 2)                                        AS TOTAL_KM,
    ROUND(COALESCE(f.TOTAL_LITERS, 0), 2)                       AS TOTAL_FUEL_LITERS,
    ROUND(DIV0(f.TOTAL_LITERS, h.TOTAL_TONS), 4)                AS LITERS_PER_TONNE,
    ROUND(DIV0(f.TOTAL_LITERS, h.TOTAL_KM), 2)                  AS LITERS_PER_KM
FROM haul h
LEFT JOIN fuel f ON h.SHIFT_DATE = f.POSTING_DATE AND h.TRUCK_NAME = f.TRUCK_CODE;

-- 8.3 Dynamic Table: Ringkasan Downtime Maintenance
CREATE OR REPLACE DYNAMIC TABLE DT_MAINTENANCE_DOWNTIME_SUMMARY
    TARGET_LAG = '1 hour'
    WAREHOUSE  = WH_TRANSFORM_S
    COMMENT    = 'Dynamic Table total downtime & biaya maintenance per model & komponen.'
AS
SELECT
    MODEL,
    COMPONENTCODE,
    RESPONSIBILITY,
    COUNT(*)                        AS EVENT_COUNT,
    ROUND(SUM(ACTUALDOWNHOURS), 2)  AS TOTAL_ACTUAL_DOWN_HRS,
    ROUND(SUM(PLANNEDDOWNHOURS), 2) AS TOTAL_PLANNED_DOWN_HRS,
    ROUND(SUM(COST), 2)             AS TOTAL_COST
FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_MAINTENANCE
GROUP BY MODEL, COMPONENTCODE, RESPONSIBILITY;

-- 8.4 Materialized View: Status Fleet Terkini
CREATE OR REPLACE MATERIALIZED VIEW MV_FLEET_STATUS_CURRENT
    COMMENT = 'Materialized View jumlah truk aktif vs decommissioned per model & site.'
AS
SELECT
    SITE,
    EQUIPMENT_MODEL,
    STATUS,
    COUNT(*) AS UNIT_COUNT
FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_EQUIPMENTS_HAULAGE
WHERE IS_CURRENT = TRUE
GROUP BY SITE, EQUIPMENT_MODEL, STATUS;

-- 8.5 Secure View: Executive Summary (Aman untuk data sharing / BI eksternal)
CREATE OR REPLACE SECURE VIEW VW_SEC_EXECUTIVE_SUMMARY
    COMMENT = 'Secure View ringkasan eksekutif lintas haulage, fuel, dan maintenance.'
AS
SELECT
    h.SHIFT_DATE,
    COUNT(DISTINCT h.TRUCK_NAME)        AS ACTIVE_TRUCKS,
    ROUND(SUM(h.TOTAL_TONNES), 2)       AS DAILY_TONNES,
    ROUND(SUM(f.TOTAL_FUEL_LITERS), 2)  AS DAILY_FUEL_LITERS,
    ROUND(DIV0(SUM(f.TOTAL_FUEL_LITERS), SUM(h.TOTAL_TONNES)), 4) AS DAILY_L_PER_T
FROM SCH_GOLD.DT_DAILY_HAULAGE_KPI h
LEFT JOIN SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK f
    ON h.SHIFT_DATE = f.SHIFT_DATE AND h.TRUCK_NAME = f.TRUCK_NAME
GROUP BY h.SHIFT_DATE;

-- 8.6 Wide 360 View: Truck 360
CREATE OR REPLACE VIEW VW_TRUCK_360
    COMMENT = 'Pandangan 360 derajat per truk (master, haulage, fuel, maintenance).'
AS
SELECT
    e.EQUIPMENT_ID,
    e.EQUIPMENT_MODEL,
    e.FLEET_NAME,
    e.STATUS,
    COALESCE(h.TOTAL_TONNES, 0)         AS TOTAL_TONNES_30D,
    COALESCE(f.TOTAL_FUEL_LITERS, 0)    AS TOTAL_FUEL_LITERS_30D,
    COALESCE(m.TOTAL_DOWN_HRS, 0)       AS TOTAL_DOWN_HRS_30D
FROM SCH_SILVER.TBL_DP_EQUIPMENTS_HAULAGE e
LEFT JOIN (
    SELECT TRUCK_NAME, SUM(TOTAL_TONNES) AS TOTAL_TONNES
    FROM SCH_GOLD.DT_DAILY_HAULAGE_KPI GROUP BY 1
) h ON h.TRUCK_NAME = e.EQUIPMENT_ID
LEFT JOIN (
    SELECT TRUCK_NAME, SUM(TOTAL_FUEL_LITERS) AS TOTAL_FUEL_LITERS
    FROM SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK GROUP BY 1
) f ON f.TRUCK_NAME = e.EQUIPMENT_ID
LEFT JOIN (
    SELECT TRUCK_CODE, SUM(ACTUALDOWNHOURS) AS TOTAL_DOWN_HRS
    FROM SCH_SILVER.TBL_DP_F_OPERATION_MAINTENANCE GROUP BY 1
) m ON m.TRUCK_CODE = e.EQUIPMENT_ID
WHERE e.IS_CURRENT = TRUE;


-- ============================================================================
-- SECTION 9: SCH_UTILITY & DBT_TEST__AUDIT (OPS, FINOPS, DATA QUALITY)
-- Role: ACCOUNTADMIN / SYSADMIN
-- ============================================================================
USE ROLE ACCOUNTADMIN;
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_UTILITY;

-- 9.1 View Observability Tasks (mirror ops_snow_domain_tasks)
CREATE OR REPLACE VIEW OPS_SNOW_DOMAIN_TASKS AS
SELECT
    ID AS TASK_ID,
    DATABASE_NAME,
    SCHEMA_NAME,
    NAME AS TASK_NAME,
    WAREHOUSE_NAME,
    SCHEDULE AS ROOT_SCHEDULE,
    STATE,
    COMMENT
FROM SNOWFLAKE.ACCOUNT_USAGE.TASK_VERSIONS
WHERE COMMENT ILIKE '%snow-domain:%' OR SCHEMA_NAME IN ('SCH_UTILITY', 'SCH_SILVER')
QUALIFY ROW_NUMBER() OVER (PARTITION BY NAME ORDER BY GRAPH_VERSION DESC) = 1;

-- 9.2 Tabel FinOps Cost Daily (Warehouse Credits + Idle Share)
CREATE OR REPLACE TABLE OPS_COST_DAILY (
    USAGE_DATE          DATE PRIMARY KEY,
    WAREHOUSE_NAME      VARCHAR(100),
    CREDITS_QUERIES     NUMBER(14,6),
    CREDITS_IDLE_SHARE  NUMBER(14,6),
    CREDITS_TOTAL       NUMBER(14,6),
    COST_USD            NUMBER(14,2),
    UPDATED_AT_WITA     TIMESTAMP_TZ DEFAULT CONVERT_TIMEZONE('Asia/Makassar', CURRENT_TIMESTAMP())
) COMMENT = 'Ringkasan biaya kredit Snowflake harian (WITA).';

INSERT INTO OPS_COST_DAILY (USAGE_DATE, WAREHOUSE_NAME, CREDITS_QUERIES, CREDITS_IDLE_SHARE, CREDITS_TOTAL, COST_USD)
SELECT
    DATEADD('day', -SEQ4(), CURRENT_DATE()),
    CASE MOD(SEQ4(), 3) WHEN 0 THEN 'WH_TRANSFORM_S' WHEN 1 THEN 'WH_BI_M' ELSE 'WH_OPS_XS' END,
    ROUND(UNIFORM(1, 8, RANDOM()) + UNIFORM(0, 99, RANDOM()) / 100.0, 4),
    ROUND(UNIFORM(0, 150, RANDOM()) / 100.0, 4),
    0,
    0
FROM TABLE(GENERATOR(ROWCOUNT => 14));

UPDATE OPS_COST_DAILY
SET CREDITS_TOTAL = CREDITS_QUERIES + CREDITS_IDLE_SHARE,
    COST_USD      = ROUND((CREDITS_QUERIES + CREDITS_IDLE_SHARE) * 3.00, 2);

-- 9.3 Tabel Cortex AI Cost Daily
CREATE OR REPLACE TABLE OPS_AI_COST_DAILY (
    USAGE_DATE     DATE,
    MODEL_NAME     VARCHAR(100),
    INPUT_TOKENS   NUMBER(18,0),
    OUTPUT_TOKENS  NUMBER(18,0),
    AI_CREDITS     NUMBER(14,6),
    CALLS          NUMBER(12,0),
    COST_USD       NUMBER(14,4)
) COMMENT = 'Tracking pemakaian token & kredit Cortex AI harian.';

INSERT INTO OPS_AI_COST_DAILY VALUES
    (CURRENT_DATE() - 1, 'llama3.3-70b',  125400, 38200, 0.4250, 86, 1.2750),
    (CURRENT_DATE(),     'mistral-large', 98200,  29100, 0.3120, 62, 0.9360);

-- 9.4 Data Quality Tracking di DBT_TEST__AUDIT
USE SCHEMA DEV_ENT_AMMAN_DATA.DBT_TEST__AUDIT;

CREATE OR REPLACE TABLE DQ_MODEL_SCORES (
    RUN_ID          VARCHAR(64),
    MODEL_NAME      VARCHAR(200),
    DIMENSION       VARCHAR(50),
    TESTS_TOTAL     NUMBER(10,0),
    TESTS_PASSED    NUMBER(10,0),
    TESTS_FAILED    NUMBER(10,0),
    TESTS_WARNED    NUMBER(10,0),
    SCORE_PCT       NUMBER(5,2),
    EVALUATED_AT    TIMESTAMP_TZ DEFAULT CONVERT_TIMEZONE('Asia/Makassar', CURRENT_TIMESTAMP())
) COMMENT = 'Skor Data Quality per model dan dimensi (mirror macro dq_store_scores).';

INSERT INTO DQ_MODEL_SCORES (RUN_ID, MODEL_NAME, DIMENSION, TESTS_TOTAL, TESTS_PASSED, TESTS_FAILED, TESTS_WARNED, SCORE_PCT) VALUES
    ('RUN-20261228', 'tbl_dp_equipments_haulage', 'completeness', 10, 10, 0, 0, 100.00),
    ('RUN-20261228', 'tbl_dp_equipments_haulage', 'uniqueness',   4,  4,  0, 0, 100.00),
    ('RUN-20261228', 'tbl_dp_f_operation_haul',   'validity',     8,  7,  0, 1, 93.75),
    ('RUN-20261228', 'tbl_dp_f_fuel_volume',      'accuracy',     6,  6,  0, 0, 100.00);


-- ============================================================================
-- SECTION 10: ADVANCED FEATURES (STREAMS, TASKS DAG, UDF, SP, ALERT, DMF,
--             SEARCH OPTIMIZATION, ZERO-COPY CLONE, TIME TRAVEL)
-- Role: ACCOUNTADMIN / SYSADMIN
-- ============================================================================
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_ML_AI;

-- 10.1 Search Optimization pada kolom lookup high-cardinality
ALTER TABLE DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
    ADD SEARCH OPTIMIZATION ON EQUALITY(TRUCK_NAME, SHOVEL_ID, BENCH);

-- 10.2 SQL UDF: Menghitung produktivitas (ton/jam)
CREATE OR REPLACE FUNCTION FN_CALC_PRODUCTIVITY_TPH(tons NUMBER, cycle_min NUMBER)
RETURNS NUMBER(12,2)
LANGUAGE SQL
COMMENT = 'Menghitung produktivitas truk dalam satuan ton per jam.'
AS $$
    ROUND(DIV0(tons * 60.0, cycle_min), 2)
$$;

-- 10.3 Python UDF: Kategori efisiensi bahan bakar
CREATE OR REPLACE FUNCTION FN_CLASSIFY_FUEL_EFFICIENCY(liters_per_tonne FLOAT)
RETURNS STRING
LANGUAGE PYTHON
RUNTIME_VERSION = '3.11'
HANDLER = 'classify_eff'
COMMENT = 'Klasifikasi efisiensi BBM menggunakan Python UDF.'
AS $$
def classify_eff(lpt):
    if lpt is None:
        return 'NO_DATA'
    if lpt <= 3.5:
        return 'OPTIMAL'
    elif lpt <= 5.5:
        return 'NORMAL'
    else:
        return 'HIGH_CONSUMPTION'
$$;

-- 10.4 Stored Procedure (Snowflake Scripting): Automated DQ Audit Logger
CREATE OR REPLACE PROCEDURE SP_RUN_QUICK_DQ_CHECK()
RETURNS STRING
LANGUAGE SQL
COMMENT = 'Menjalankan cek kualitas data cepat pada tabel silver dan mencatat hasilnya.'
AS $$
DECLARE
    null_trucks INTEGER DEFAULT 0;
    total_rows  INTEGER DEFAULT 0;
BEGIN
    SELECT COUNT(*), COUNT_IF(TRUCK_NAME IS NULL)
    INTO :total_rows, :null_trucks
    FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL;

    INSERT INTO DEV_ENT_AMMAN_DATA.DBT_TEST__AUDIT.DQ_MODEL_SCORES
        (RUN_ID, MODEL_NAME, DIMENSION, TESTS_TOTAL, TESTS_PASSED, TESTS_FAILED, TESTS_WARNED, SCORE_PCT)
    VALUES (
        'SP-' || TO_VARCHAR(CURRENT_TIMESTAMP(), 'YYYYMMDDHH24MISS'),
        'tbl_dp_f_operation_haul',
        'completeness',
        1,
        IFF(:null_trucks = 0, 1, 0),
        IFF(:null_trucks > 0, 1, 0),
        0,
        IFF(:total_rows > 0, ROUND((1 - (:null_trucks / :total_rows)) * 100, 2), 0)
    );

    RETURN 'DQ Check selesai. Total baris: ' || :total_rows || ', NULL truck: ' || :null_trucks;
END;
$$;

-- 10.5 Stream + Task DAG (Root Task -> Child Task)
CREATE OR REPLACE STREAM DEV_ENT_AMMAN_DATA.SCH_BRONZE.STR_HAUL_CYCLE_CHANGES
    ON TABLE DEV_ENT_AMMAN_DATA.SCH_BRONZE.STG_HAUL_CYCLE
    APPEND_ONLY = TRUE
    COMMENT = 'CDC Stream untuk menangkap baris baru di STG_HAUL_CYCLE.';

CREATE OR REPLACE TASK DEV_ENT_AMMAN_DATA.SCH_UTILITY.TSK_ROOT_HAUL_CDC
    WAREHOUSE = WH_TRANSFORM_S
    SCHEDULE  = 'USING CRON 0 6 * * * Asia/Makassar'
    COMMENT   = 'snow-domain:haulage | Root task sinkronisasi harian pukul 06:00 WITA.'
    WHEN SYSTEM$STREAM_HAS_DATA('DEV_ENT_AMMAN_DATA.SCH_BRONZE.STR_HAUL_CYCLE_CHANGES')
AS
    CALL DEV_ENT_AMMAN_DATA.SCH_ML_AI.SP_RUN_QUICK_DQ_CHECK();

CREATE OR REPLACE TASK DEV_ENT_AMMAN_DATA.SCH_UTILITY.TSK_CHILD_LOG_HEARTBEAT
    WAREHOUSE = WH_OPS_XS
    AFTER DEV_ENT_AMMAN_DATA.SCH_UTILITY.TSK_ROOT_HAUL_CDC
    COMMENT   = 'snow-domain:haulage | Child task logging selesai pipeline.'
AS
    SELECT CURRENT_TIMESTAMP() AS HEARTBEAT_AT;

-- Catatan: Task sengaja dibiarkan SUSPENDED agar tidak mengonsumsi kredit trial.
-- Untuk mengaktifkan (urutan child dulu baru root):
-- ALTER TASK DEV_ENT_AMMAN_DATA.SCH_UTILITY.TSK_CHILD_LOG_HEARTBEAT RESUME;
-- ALTER TASK DEV_ENT_AMMAN_DATA.SCH_UTILITY.TSK_ROOT_HAUL_CDC RESUME;

-- 10.6 Data Metric Function (DMF) Custom + Built-in Demo
USE SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOVERNANCE;

CREATE OR REPLACE DATA METRIC FUNCTION DMF_INVALID_TONS_COUNT(
    arg_t TABLE (arg_c NUMBER)
)
RETURNS NUMBER
COMMENT = 'Menghitung baris dengan nilai tonase <= 0 atau > 450.'
AS $$
    SELECT COUNT_IF(arg_c <= 0 OR arg_c > 450) FROM arg_t
$$;

-- Contoh pasang DMF ke tabel (dijadwalkan saat ada perubahan data):
-- ALTER TABLE DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
--     SET DATA_METRIC_SCHEDULE = 'TRIGGER_ON_CHANGES';
-- ALTER TABLE DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
--     ADD DATA METRIC FUNCTION SNOWFLAKE.CORE.NULL_COUNT ON (TRUCK_NAME);

-- 10.7 Snowflake Alert (Template monitoring kredit tinggi)
CREATE OR REPLACE ALERT DEV_ENT_AMMAN_DATA.SCH_UTILITY.ALRT_HIGH_DAILY_CREDITS
    WAREHOUSE = WH_OPS_XS
    SCHEDULE  = 'USING CRON 0 8 * * * Asia/Makassar'
    COMMENT   = 'Alert jika total kredit harian melebihi 10 kredit.'
    IF (EXISTS (
        SELECT 1
        FROM DEV_ENT_AMMAN_DATA.SCH_UTILITY.OPS_COST_DAILY
        WHERE USAGE_DATE = CURRENT_DATE()
          AND CREDITS_TOTAL > 10
    ))
    THEN
        CALL SYSTEM$LOG_INFO('ALERT: Kredit harian Snowflake melebihi threshold 10 kredit!');

-- 10.8 Zero-Copy Clone & Time Travel Contoh Query
-- CREATE SCHEMA DEV_ENT_AMMAN_DATA.SCH_SILVER_SANDBOX_CLONE CLONE DEV_ENT_AMMAN_DATA.SCH_SILVER;
-- SELECT COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL AT (OFFSET => -60*5);


-- ============================================================================
-- SECTION 11: LEAST-PRIVILEGE RBAC GRANTS UNTUK LENSADATA & VERIFIKASI
-- Role: ACCOUNTADMIN / SECURITYADMIN
-- ============================================================================
USE ROLE ACCOUNTADMIN;

-- Akses metadata & usage untuk service role LensaData
GRANT IMPORTED PRIVILEGES ON DATABASE SNOWFLAKE TO ROLE RL_INGESTION_LENSADATA;

GRANT USAGE ON WAREHOUSE WH_OPS_XS TO ROLE RL_INGESTION_LENSADATA;
GRANT USAGE ON DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
GRANT USAGE ON ALL SCHEMAS IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
GRANT USAGE ON FUTURE SCHEMAS IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;

-- Read-only SELECT & REFERENCES (termasuk future objects) untuk profiling & lineage
GRANT SELECT, REFERENCES ON ALL TABLES IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
GRANT SELECT, REFERENCES ON FUTURE TABLES IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
GRANT SELECT ON ALL VIEWS IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
GRANT SELECT ON FUTURE VIEWS IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
GRANT SELECT ON ALL DYNAMIC TABLES IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
GRANT SELECT ON FUTURE DYNAMIC TABLES IN DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_INGESTION_LENSADATA;
-- Catatan: Materialized View & Secure View sudah otomatis tercakup dalam GRANT SELECT ON ALL VIEWS di atas.

-- Akses metadata governance tags
GRANT READ ON ALL TAGS IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOVERNANCE TO ROLE RL_INGESTION_LENSADATA;

-- Akses untuk BI Analyst (Hanya SCH_GOLD)
GRANT USAGE ON WAREHOUSE WH_BI_M TO ROLE RL_ANALYST_BI;
GRANT USAGE ON DATABASE DEV_ENT_AMMAN_DATA TO ROLE RL_ANALYST_BI;
GRANT USAGE ON SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOLD TO ROLE RL_ANALYST_BI;
GRANT SELECT ON ALL TABLES IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOLD TO ROLE RL_ANALYST_BI;
GRANT SELECT ON ALL VIEWS IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOLD TO ROLE RL_ANALYST_BI;
GRANT SELECT ON ALL DYNAMIC TABLES IN SCHEMA DEV_ENT_AMMAN_DATA.SCH_GOLD TO ROLE RL_ANALYST_BI;

-- ============================================================================
-- SMOKE TEST & VERIFIKASI AKHIR
-- ============================================================================
CALL DEV_ENT_AMMAN_DATA.SCH_ML_AI.SP_RUN_QUICK_DQ_CHECK();

SELECT 'SCH_BRONZE.STG_HAUL_CYCLE'            AS OBJECT_NAME, COUNT(*) AS ROW_CNT FROM DEV_ENT_AMMAN_DATA.SCH_BRONZE.STG_HAUL_CYCLE
UNION ALL SELECT 'SCH_SILVER.TBL_DP_EQUIPMENTS_HAULAGE', COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_EQUIPMENTS_HAULAGE
UNION ALL SELECT 'SCH_SILVER.TBL_DP_OPERATOR_EMPLOYEE',  COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_OPERATOR_EMPLOYEE
UNION ALL SELECT 'SCH_SILVER.TBL_DP_F_OPERATION_HAUL',   COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
UNION ALL SELECT 'SCH_SILVER.TBL_DP_F_FUEL_VOLUME',      COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_FUEL_VOLUME
UNION ALL SELECT 'SCH_SILVER.TBL_DP_F_SENSOR_GPS',       COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_SENSOR_GPS
UNION ALL SELECT 'SCH_GOLD.DT_DAILY_HAULAGE_KPI',        COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_GOLD.DT_DAILY_HAULAGE_KPI
UNION ALL SELECT 'SCH_UTILITY.OPS_COST_DAILY',           COUNT(*) FROM DEV_ENT_AMMAN_DATA.SCH_UTILITY.OPS_COST_DAILY;

-- Cek tag yang menempel pada tabel di DEV_ENT_AMMAN_DATA
SELECT *
FROM TABLE(
    DEV_ENT_AMMAN_DATA.INFORMATION_SCHEMA.TAG_REFERENCES_ALL_COLUMNS(
        'DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL', 'TABLE'
    )
);

-- Uji Python UDF & SQL UDF
SELECT
    TRUCK_NAME,
    DEV_ENT_AMMAN_DATA.SCH_ML_AI.FN_CLASSIFY_FUEL_EFFICIENCY(LITERS_PER_TONNE) AS FUEL_EFF_CATEGORY
FROM DEV_ENT_AMMAN_DATA.SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK
LIMIT 10;

-- Selesai! Akun Snowflake trial Anda sekarang siap di-ingest oleh LensaData.