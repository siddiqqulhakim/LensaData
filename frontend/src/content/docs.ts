export type DocCategory = 'Security & Auth' | 'Ingestion' | 'Governance' | 'AI & Search' | 'Operations'

export type DocCalloutTone = 'info' | 'warning' | 'tip'

export interface DocCodeTab {
  id: string
  label: string
  summary?: string
  steps?: string[]
  language: string
  code: string
}

export interface DocTable {
  headers: string[]
  rows: string[][]
}

export interface DocSection {
  id: string
  title: string
  body?: string
  callout?: {
    tone: DocCalloutTone
    title: string
    body: string
  }
  table?: DocTable
  codeBlock?: {
    label?: string
    language: string
    code: string
  }
  codeTabs?: DocCodeTab[]
  checklist?: string[]
}

export interface DocGuide {
  slug: string
  title: string
  summary: string
  category: DocCategory
  readMinutes: number
  tags: string[]
  sections: DocSection[]
}

export const DOC_CATEGORIES: DocCategory[] = ['Security & Auth', 'Ingestion', 'Governance', 'AI & Search', 'Operations']

export const DOC_GUIDES: DocGuide[] = [
  {
    slug: 'sso-oidc-setup',
    title: 'SSO & OIDC Authentication Setup',
    summary:
      'Configure production Single Sign-On (OIDC Authorization Code + PKCE S256 + JWKS) with Microsoft Entra ID, Keycloak, or Google Workspace.',
    category: 'Security & Auth',
    readMinutes: 8,
    tags: ['oidc', 'sso', 'keycloak', 'entra id', 'google', 'pkce', 'jwks', 'production'],
    sections: [
      {
        id: 'architecture',
        title: '1. Recommended Architecture & Snowflake OAuth Clarification',
        body: [
          'Connect LensaData directly to your **corporate Identity Provider (Microsoft Entra ID, Keycloak, Okta, or Google Workspace)** via standard **OpenID Connect (OIDC) Authorization Code + PKCE (`S256`)** — ideally the **same IdP** that federates Snowflake SAML SSO so users enjoy seamless single sign-on across both tools.',
          'LensaData verifies ID Tokens using the provider discovery document (`/.well-known/openid-configuration`) and cached JWKS (`RS256/384/512` and `ES256/384/512`, with automatic key-rotation refresh).',
        ].join('\n\n'),
        callout: {
          tone: 'info',
          title: 'Why not Snowflake Custom OAuth (CREATE SECURITY INTEGRATION TYPE=OAUTH)?',
          body: 'Snowflake Custom OAuth is an OAuth 2.0 flow for issuing SQL access tokens into Snowflake — it is not a general-purpose OIDC Identity Provider and does not publish standard JWKS-signed ID Tokens. Always integrate LensaData web authentication with your corporate OIDC IdP.',
        },
      },
      {
        id: 'common-settings',
        title: '2. Common OIDC Parameters & Reverse Proxy Notes',
        table: {
          headers: ['Parameter', 'Value / Requirement'],
          rows: [
            ['Grant / Flow', 'Authorization Code + PKCE (S256)'],
            ['Callback / Redirect URI', 'https://<lensadata-host>/api/v1/auth/callback (local: http://localhost:3000/api/v1/auth/callback)'],
            ['Default Scopes', 'openid profile email'],
            ['Client Authentication', 'client_secret_post (client_id + client_secret + code_verifier in form body)'],
            ['Supported JWS Algorithms', 'RS256, RS384, RS512, ES256, ES384, ES512'],
          ],
        },
        callout: {
          tone: 'warning',
          title: 'Running behind an external TLS terminator / Load Balancer',
          body: 'Although frontend Nginx forwards Host and X-Forwarded-Proto headers, always set OIDC_REDIRECT_URI explicitly in .env using your public https:// origin (never rely on internal container $scheme).',
        },
      },
      {
        id: 'provider-guides',
        title: '3. Provider-Specific Configuration',
        body: 'Select your Identity Provider below for registration steps and ready-to-use `.env` snippets.',
        codeTabs: [
          {
            id: 'entra-id',
            label: 'Microsoft Entra ID',
            summary: 'Use a single-tenant App Registration so the token issuer (`iss`) matches the v2.0 discovery document exactly.',
            steps: [
              'Open Microsoft Entra admin center → App registrations → New registration (Single tenant).',
              'Add Web Redirect URI: `https://<lensadata-host>/api/v1/auth/callback`.',
              'Create a Client Secret under Certificates & secrets (store in your secret manager, never commit to git).',
              'Under Token configuration → Add optional claim (ID), add `email` (and `groups` if syncing IdP groups). LensaData also falls back to `preferred_username` / `upn` and tolerates omitted `email_verified`.',
            ],
            language: 'env',
            code: `OIDC_PROVIDER_NAME=Microsoft Entra ID
OIDC_ISSUER=https://login.microsoftonline.com/<TENANT_ID>/v2.0
OIDC_CLIENT_ID=<APPLICATION_CLIENT_ID>
OIDC_CLIENT_SECRET=<CLIENT_SECRET>
OIDC_REDIRECT_URI=https://<lensadata-host>/api/v1/auth/callback
OIDC_SCOPES=openid profile email
OIDC_EMAIL_CLAIM=email
OIDC_NAME_CLAIM=name
OIDC_GROUPS_CLAIM=groups
OIDC_LOGOUT_URL=https://login.microsoftonline.com/<TENANT_ID>/oauth2/v2.0/logout
OIDC_ALLOWED_DOMAINS=your-company.com`,
          },
          {
            id: 'keycloak',
            label: 'Keycloak',
            summary: 'Confidential OpenID Connect client with Standard Flow + PKCE S256 enabled.',
            steps: [
              'In your Keycloak realm, go to Clients → Create client (Client type: OpenID Connect).',
              'Enable Client authentication (On), Standard flow (On), and set PKCE Code Challenge Method to `S256`.',
              'Add Valid redirect URI: `https://<lensadata-host>/api/v1/auth/callback`.',
              '(Optional) Add a Group Membership protocol mapper with Token Claim Name `groups` and Add to ID token = ON.',
            ],
            language: 'env',
            code: `OIDC_PROVIDER_NAME=Keycloak SSO
OIDC_ISSUER=https://<keycloak-host>/realms/<realm>
OIDC_CLIENT_ID=<client-id>
OIDC_CLIENT_SECRET=<client-secret>
OIDC_REDIRECT_URI=https://<lensadata-host>/api/v1/auth/callback
OIDC_SCOPES=openid profile email
OIDC_EMAIL_CLAIM=email
OIDC_NAME_CLAIM=name
OIDC_GROUPS_CLAIM=groups
OIDC_LOGOUT_URL=https://<keycloak-host>/realms/<realm>/protocol/openid-connect/logout
OIDC_ALLOWED_DOMAINS=your-company.com`,
          },
          {
            id: 'google',
            label: 'Google Workspace',
            summary: 'Always configure OIDC_ALLOWED_DOMAINS so personal @gmail.com accounts are rejected.',
            steps: [
              'Open Google Cloud Console → APIs & Services → Credentials → Create OAuth client ID (Web application).',
              'Add Authorized redirect URI: `https://<lensadata-host>/api/v1/auth/callback`.',
              'Set `OIDC_ALLOWED_DOMAINS` to your Google Workspace domain(s) to block public Gmail accounts.',
              'Leave `OIDC_GROUPS_CLAIM` and `OIDC_LOGOUT_URL` empty (standard Google OIDC does not emit groups or an end_session_endpoint).',
            ],
            language: 'env',
            code: `OIDC_PROVIDER_NAME=Google Workspace
OIDC_ISSUER=https://accounts.google.com
OIDC_CLIENT_ID=<google-client-id>.apps.googleusercontent.com
OIDC_CLIENT_SECRET=<google-client-secret>
OIDC_REDIRECT_URI=https://<lensadata-host>/api/v1/auth/callback
OIDC_SCOPES=openid profile email
OIDC_EMAIL_CLAIM=email
OIDC_NAME_CLAIM=name
OIDC_GROUPS_CLAIM=
OIDC_LOGOUT_URL=
OIDC_ALLOWED_DOMAINS=your-company.com`,
          },
        ],
      },
      {
        id: 'production-env',
        title: '4. Fail-Closed Production Environment',
        body: 'Outside `APP_ENV=development`, LensaData enforces **fail-closed** authentication: startup is rejected if `AUTH_MODE` is set to `dev` or `both`, and `/api/v1/auth/dev-users` + `/api/v1/auth/dev-login` always return `404`.',
        codeBlock: {
          label: 'Production .env template',
          language: 'env',
          code: `APP_ENV=production
AUTH_MODE=oidc
COOKIE_SECURE=true
SESSION_SECRET=<32-byte-random-hex>
SECRETS_ENCRYPTION_KEY=<32-byte-random-hex>
SESSION_TTL_HOURS=12
INGESTION_SERVICE_TOKEN=<24-byte-random-hex>

OIDC_PROVIDER_NAME=Corporate SSO
OIDC_ISSUER=https://...
OIDC_CLIENT_ID=...
OIDC_CLIENT_SECRET=...
OIDC_REDIRECT_URI=https://<lensadata-host>/api/v1/auth/callback
OIDC_SCOPES=openid profile email
OIDC_ALLOWED_DOMAINS=your-company.com`,
        },
      },
      {
        id: 'provisioning-security',
        title: '5. User Provisioning, Placeholder Guard & Audit Trail',
        body: [
          '- **New SSO users** are auto-provisioned (`auth_provider = "oidc"`, `is_active = true`) with **zero role bindings** (strict default-deny across Catalog, Marketplace, Governance, and Admin; only `/me`, `/logout`, and `/docs` remain accessible) **unless** an admin marks a non-privileged role (such as `viewer`) as the **Default Role** under **Settings → Roles & Permissions**.',
          '- **Pre-provisioned active users** (created by an admin before first login) automatically link their `oidc_subject` on first SSO sign-in.',
          '- **Placeholder guard:** `@placeholder.local` accounts generated by dbt `data_owner` sync are **never** auto-merged with real SSO users (`account_conflict`).',
          '- **Audit trail:** `auth.oidc_login`, `auth.oidc_login_failed`, `auth.oidc_provisioned`, and `auth.logout` are written to the append-only `audit_logs` table without ever logging `code`, `id_token`, `access_token`, or `client_secret`.',
        ].join('\n'),
      },
      {
        id: 'golive-checklist',
        title: '6. Go-Live Verification Checklist',
        body: 'Tick off each check when cutting over a live IdP:',
        checklist: [
          'GET /api/v1/auth/providers returns {"dev_enabled": false, "oidc_enabled": true, ...}.',
          'GET /api/v1/auth/dev-users and POST /api/v1/auth/dev-login both return 404.',
          'Clicking "Sign in with ..." on /login redirects to the IdP and returns to /api/v1/auth/callback with an HttpOnly; Secure; SameSite=Lax session cookie.',
          'GET /api/v1/me returns auth_provider: "oidc" and permissions: [] for a brand-new user.',
          'Signing in with an email outside OIDC_ALLOWED_DOMAINS redirects to /login?error=unauthorized_domain and logs auth.oidc_login_failed.',
          'Deactivating a user in Settings → Users blocks subsequent SSO sign-ins with inactive_user.',
          'Signing out clears the session cookie, records auth.logout, and redirects to OIDC_LOGOUT_URL when configured.',
        ],
      },
    ],
  },
  {
    slug: 'snowflake-ingestion',
    title: 'Snowflake Connector & Privileges Setup',
    summary:
      'Set up a read-only Snowflake service account, grant metadata/ACCOUNT_USAGE privileges, and enable Semantic Views, Policies, Sample Data, Lineage, and Internal Marketplace discovery.',
    category: 'Ingestion',
    readMinutes: 6,
    tags: ['snowflake', 'ingestion', 'privileges', 'semantic views', 'policies', 'marketplace', 'lineage'],
    sections: [
      {
        id: 'sf-role-setup',
        title: '1. Create a Read-Only Governance Role',
        body: 'LensaData only performs **read-only** metadata introspection against Snowflake. Grant the ingestion role `USAGE` on target databases/schemas plus `IMPORTED PRIVILEGES ON DATABASE SNOWFLAKE` to unlock `ACCOUNT_USAGE` views (Policies, Grants, Access/Query History lineage, and Internal Sharing listings).',
        codeBlock: {
          label: 'Example read-only Snowflake grants (adjust role/db names)',
          language: 'sql',
          code: `-- 1. Access to SNOWFLAKE.ACCOUNT_USAGE (policies, grants, lineage, listings)
GRANT IMPORTED PRIVILEGES ON DATABASE SNOWFLAKE TO ROLE LENSADATA_GOV_ROLE;

-- 2. Metadata visibility on target databases & schemas
GRANT USAGE ON DATABASE ANALYTICS_DB TO ROLE LENSADATA_GOV_ROLE;
GRANT USAGE ON ALL SCHEMAS IN DATABASE ANALYTICS_DB TO ROLE LENSADATA_GOV_ROLE;
GRANT REFERENCES ON ALL TABLES IN DATABASE ANALYTICS_DB TO ROLE LENSADATA_GOV_ROLE;
GRANT REFERENCES ON ALL VIEWS IN DATABASE ANALYTICS_DB TO ROLE LENSADATA_GOV_ROLE;

-- 3. Optional: SELECT only if enabling opt-in Sample Data previews
-- GRANT SELECT ON ALL TABLES IN SCHEMA ANALYTICS_DB.GOLD TO ROLE LENSADATA_GOV_ROLE;

-- 4. Optional: Provider listing manifest/usage_examples for non-owned Internal Sharing listings
-- GRANT USAGE ON LISTING MY_DATA_PRODUCT TO ROLE LENSADATA_GOV_ROLE;`,
        },
      },
      {
        id: 'sf-service-config',
        title: '2. Register the Service in LensaData',
        body: [
          '1. Navigate to **Settings → Ingestion → + Add Service** and choose **Snowflake**.',
          '2. Enter Account Identifier, Warehouse, Role, User, and either **Password** or **RSA Private Key (PEM)** credentials. Secrets are encrypted at rest with AES-256-GCM using `SECRETS_ENCRYPTION_KEY` (automatically falling back to `SESSION_SECRET` when migrating existing services).',
          '3. Click **Test Connection** to run the live capability probe (`semantic_views`, `policy_references`, `grants`, `access_history`, `internal_marketplace`). Missing privileges produce graceful warnings rather than failing the entire run.',
          '4. Optionally configure recurring automated syncs under **Settings → Ingestion → Schedules** using 5-field cron expressions and IANA timezones (e.g. `Asia/Jakarta`). Table-level and column-level Snowflake tags (both direct and inherited) are captured via `TAG_REFERENCES_ALL_COLUMNS` and `ACCOUNT_USAGE`.',
        ].join('\n'),
        callout: {
          tone: 'tip',
          title: 'Opt-in Sample Data & PII Protection',
          body: 'Sample Data extraction is disabled by default (include_sample_data=false). When enabled, LensaData enforces STATEMENT_TIMEOUT_IN_SECONDS, caps rows (1–50), and applies defense-in-depth redaction on both worker ingest and API reads for masked, PII, or restricted columns.',
        },
      },
      {
        id: 'sf-marketplace-discovery',
        title: '3. Internal Marketplace & Internal Sharing Discovery',
        body: 'LensaData automatically discovers Snowflake Data Products from **Internal Marketplace** (`SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE`), **Internal Sharing** (`IS_SHARED_WITH_ME = TRUE`, `SHOW LISTINGS`, and `SNOWFLAKE.ACCOUNT_USAGE.LISTINGS`), resolves member objects via `SHOW GRANTS TO SHARE` / `ACCOUNT_USAGE.GRANTS_TO_SHARES`, and pulls Quick Start Examples (`usage_examples`) and Data Dictionaries (`data_dictionary_url`).',
      },
    ],
  },
  {
    slug: 'dbt-integration',
    title: 'dbt Artifacts & Data Quality Integration',
    summary:
      'Link a dbt connector to your Snowflake service for Zero-Data-Loss FQN merging, automated domain/owner sync, and DQ_CURRENT_SCORE materialization.',
    category: 'Ingestion',
    readMinutes: 5,
    tags: ['dbt', 'manifest', 'data quality', 'dq_current_score', 'lineage'],
    sections: [
      {
        id: 'dbt-target-service',
        title: '1. Link dbt to Your Target Warehouse Service',
        body: 'Create a **dbt** service under **Settings → Ingestion → + Add Service** and select your Snowflake connector in **Target Service**. This ensures dbt models resolve to the exact same canonical 4-segment FQN (`<service>.<database>.<schema>.<table>`) so dbt documentation, lineage, and DQ scores merge cleanly with Snowflake physical metadata.',
      },
      {
        id: 'dbt-upload',
        title: '2. Upload Artifacts via UI or CLI',
        body: 'Upload `manifest.json` (required), plus optional `catalog.json` (column types & stats) and `run_results.json` (dbt test outcomes for Data Quality) directly from **Settings → Ingestion → Upload Artifacts** (up to 100 MiB), or automate via CI using the worker CLI:',
        codeBlock: {
          label: 'CLI ingestion command (CI/CD pipeline)',
          language: 'bash',
          code: `python -m metadata_worker ingest-dbt \\
  --dir ./target \\
  --service-name my_dbt_service \\
  --api-url https://<lensadata-host> \\
  --token "$INGESTION_SERVICE_TOKEN"`,
        },
      },
      {
        id: 'dbt-dq-meta',
        title: '3. Automated Metadata & DQ_CURRENT_SCORE Sync',
        table: {
          headers: ['dbt Model Meta / Artifact', 'Behavior in LensaData'],
          rows: [
            ['meta.data_domain', 'Auto-assigns asset to matching Domain (skipped if manually overridden in UI)'],
            ['meta.data_owner', 'Resolves active user or creates a non-login @placeholder.local owner record'],
            ['run_results.json (tests)', 'Upserts quality_assertions and automatically recomputes dq_current_score by asset & 6 DQ dimensions'],
            ['raw_code / compiled_code', 'Stored under SQL tab for technical catalog users (never exposed in public Marketplace DTOs)'],
          ],
        },
      },
    ],
  },
  {
    slug: 'governance-marketplace',
    title: 'Governance, Approvals & Marketplace Guide',
    summary:
      'Understand Domains, Glossary, Classification Tag propagation, 2-stage approval workflows, manual override locks, and the Data Product Marketplace.',
    category: 'Governance',
    readMinutes: 5,
    tags: ['governance', 'domains', 'glossary', 'tags', 'approvals', 'marketplace'],
    sections: [
      {
        id: 'gov-overrides',
        title: '1. Manual Overrides & Zero-Data-Loss Sync',
        body: 'When a Data Owner or Admin edits an asset description, column description, owner, steward, domain, tier, or certification status in LensaData, a **manual override lock** is recorded so subsequent Snowflake or dbt ingestion runs never overwrite curated governance metadata. Clearing a manual value releases the lock.',
      },
      {
        id: 'gov-approvals',
        title: '2. Role-Based Inline Edits & 2-Stage Approvals',
        table: {
          headers: ['Action', 'Data Owner / Admin', 'Data Steward / Engineer / Custodian'],
          rows: [
            ['Asset Metadata Edit', 'Applied immediately (optimistic lock via edit_version)', 'Creates pending_owner approval ticket'],
            ['Glossary Term Create / Update', '2-stage review (Steward → Owner) or direct approval', 'Submits proposal to Approvals queue'],
            ['Sensitivity / PII Tag (severity ≥ 2)', 'Propagates automatically down table & column lineage', 'Submitted via governance request or applied by steward'],
          ],
        },
      },
      {
        id: 'gov-marketplace',
        title: '3. Data Product Marketplace & Documentation Tab',
        body: [
          'The **Marketplace** (`/marketplace`) provides a curated, consumer-safe storefront of Snowflake Data Products with **Overview**, **Assets**, **Data Dictionary**, **Quick Start Queries**, **Sample Data** (PII-redacted), **DQ Metrics**, **Documentation**, and **Lineage**. Technical internals such as raw DDL, compiled dbt code, and raw role grants are intentionally excluded from consumer Marketplace responses.',
          'Both **Catalog Assets** and **Marketplace Products** include a **Documentation** tab supporting inline **Markdown**, **PDF uploads** (up to 25 MiB), and interactive **Hackolade ERD JSON** diagrams (up to 20 MiB). **Glossary Terms** can also be organized into custom **Glossary Groups** under `/glossary`.',
        ].join('\n\n'),
      },
    ],
  },
  {
    slug: 'powerbi-ingestion',
    title: 'Microsoft Power BI Connector & Lineage',
    summary:
      'Connect Microsoft Power BI using an Entra ID Service Principal (OAuth2 SPN) to catalog Workspaces, Datasets, Reports, Dashboards, Dataflows, and end-to-end SQL/M lineage into Snowflake.',
    category: 'Ingestion',
    readMinutes: 6,
    tags: ['powerbi', 'power bi', 'microsoft', 'entra id', 'spn', 'scanner api', 'lineage', 'dax', 'm query', 'schedules'],
    sections: [
      {
        id: 'pbi-entra-setup',
        title: '1. Configure Microsoft Entra ID Service Principal & Power BI Tenant',
        body: [
          'LensaData authenticates to Power BI using **OAuth 2.0 Client Credentials (Service Principal / SPN)** — no personal user account or interactive token refresh is required.',
          '1. In **Microsoft Entra admin center**, create an App Registration (or reuse an existing ingestion SPN) and generate a Client Secret.',
          '2. Create a Microsoft Entra security group (e.g. `LensaData-PowerBI-Readers`) and add the Service Principal as a member.',
          '3. In the **Power BI Admin Portal → Tenant settings → Admin API settings**, enable:',
          '   - **Service principals can access read-only admin APIs** (scoped to the security group above).',
          '   - **Enhance admin APIs responses with detailed metadata** (required for dataset tables, columns, and DAX measures).',
          '   - **Enhance admin APIs responses with DAX and mashup expressions** (required for Power Query M & `Value.NativeQuery` lineage into Snowflake).',
        ].join('\n'),
        callout: {
          tone: 'info',
          title: 'Admin Scanner API vs. Standard Workspace API',
          body: 'Admin Scanner API (`use_admin_api=true`, recommended) scans entire workspaces with full table/column/DAX/mashup metadata. If tenant-wide admin access is unavailable, disable Admin API mode and add the Service Principal as Viewer to each target workspace.',
        },
      },
      {
        id: 'pbi-register-service',
        title: '2. Register the Power BI Service & Server Env Defaults',
        body: 'Navigate to **Settings → Ingestion → + Add Service → Power BI**. You can store credentials per-service (encrypted via `SECRETS_ENCRYPTION_KEY`) or reuse shared server-level defaults configured in `.env`:',
        codeBlock: {
          label: 'Optional server-level Power BI env defaults (.env)',
          language: 'env',
          code: `POWERBI_TENANT_ID=<ENTRA_TENANT_ID>
POWERBI_CLIENT_ID=<SPN_CLIENT_ID>
POWERBI_CLIENT_SECRET=<SPN_CLIENT_SECRET>`,
        },
      },
      {
        id: 'pbi-lineage-schedules',
        title: '3. End-to-End Lineage & Recurring Schedules',
        table: {
          headers: ['Capability', 'Behavior in LensaData'],
          rows: [
            ['Target Warehouse Linking', 'Power Query M (`Snowflake.Databases`) & `Value.NativeQuery` SQL are parsed via `sqlglot` to link Power BI Datasets directly to Snowflake tables/views'],
            ['Downstream Impact Analysis', 'Opening any Snowflake table displays impacted Power BI Datasets, Reports, and Dashboards in the Lineage & Impact views'],
            ['Workspace Filtering', 'Limit ingestion by Workspace IDs/names and optionally exclude personal workspaces (`My Workspace`)'],
            ['Automated Schedules', 'Configure cron + IANA timezone sync schedules under Settings → Ingestion → Schedules (overlap runs are safely skipped)'],
          ],
        },
      },
    ],
  },
  {
    slug: 'pii-compliance-audit',
    title: 'PII Masking Gap Radar, RBAC & Audit Log',
    summary:
      'Detect unprotected PII columns across lineage, configure Slack/Teams webhook alerts, manage 50 granular RBAC permissions, and export tamper-evident append-only audit logs.',
    category: 'Security & Auth',
    readMinutes: 7,
    tags: ['pii', 'masking policy', 'compliance', 'webhook', 'rbac', 'roles', 'audit log', 'append-only', 'csv', 'security'],
    sections: [
      {
        id: 'pii-gap-how',
        title: '1. How PII Masking Policy Gap Detection Works',
        body: [
          'Any classification with **`severity >= 2`** (`confidential`, `restricted`, `pii`) automatically propagates downstream along both table-level and column-level lineage (`source = "propagated"`).',
          'After every ingestion run or classification update, LensaData runs `ReconcilePiiPolicyGaps` to inspect Snowflake columns carrying a `severity >= 2` classification (manual or propagated):',
          '- **Open Gap:** Flagged whenever a classified column has no active Snowflake `MASKING_POLICY` (`is_masked = false`).',
          '- **Auto-Resolve:** Automatically closes the gap as soon as a Snowflake Masking Policy is detected on the next sync.',
          '- **Time-Bound Waivers:** Compliance officers can waive a finding with a reason and expiration timestamp (`waived_until`). Expired waivers automatically reopen.',
        ].join('\n\n'),
        callout: {
          tone: 'warning',
          title: 'Visibility Across the Platform',
          body: 'Open PII gaps appear on the dedicated Compliance dashboard (/compliance/pii-gaps), as a sidebar badge counter, and as inline warning banners inside the Asset Detail Schema & Security tabs.',
        },
      },
      {
        id: 'pii-webhook',
        title: '2. Real-Time Webhook Alerting (Slack / Microsoft Teams)',
        body: 'Set `ALERT_WEBHOOK_URL` in `.env` to dispatch non-blocking River `pii_gap_alert` notifications whenever new unprotected PII gaps are opened during a scan or ingestion run:',
        codeBlock: {
          label: 'Webhook alert configuration (.env)',
          language: 'env',
          code: `ALERT_WEBHOOK_URL=https://hooks.slack.com/services/<WORKSPACE_ID>/<CHANNEL_ID>/<WEBHOOK_TOKEN>`,
        },
      },
      {
        id: 'granular-rbac',
        title: '3. Granular RBAC (50 Permissions) & Default SSO Role',
        body: [
          'LensaData enforces **default-deny** RBAC with **50 permission codes** across Catalog, Marketplace, Quality, Governance, Documentation, Ingestion, and Administration.',
          '- Manage built-in and custom roles under **Settings → Roles & Permissions** (callers cannot grant permissions exceeding their own; built-in `admin` role is protected from lockout).',
          '- Mark at most **one non-privileged role** (such as `viewer`) as the **Default Role** so newly provisioned OIDC/SSO users immediately receive safe read-only access without manual admin intervention.',
        ].join('\n'),
      },
      {
        id: 'append-only-audit',
        title: '4. Tamper-Evident Append-Only Audit Log',
        body: 'Every state-changing action (auth events, metadata edits, approvals, role changes, PII gap actions, ingestion triggers, and service updates) is recorded in `audit_logs` with actor snapshot, `before_state`, `after_state`, field-level `diff`, `request_id`, client IP, and user agent.',
        table: {
          headers: ['Safeguard', 'Implementation'],
          rows: [
            ['Immutable Storage', 'PostgreSQL trigger `trg_audit_logs_append_only` rejects `DELETE` and arbitrary `UPDATE` statements at the database level'],
            ['Secret Redaction', 'Sensitive keys (`password`, `private_key`, `client_secret`, `token`, etc.) are automatically scrubbed before persisting'],
            ['Explorer & Export', 'Filter by actor, action, resource, status, or date range under Settings → Audit Logs, and export as JSON or formula-injection-safe CSV'],
            ['Asset History Tab', 'Inspect the complete audit timeline for any individual table or view inside Asset Detail → History'],
          ],
        },
      },
    ],
  },
  {
    slug: 'local-vector-search',
    title: 'Local ParadeDB Vector Engine & Hybrid Search',
    summary:
      'Run 100% local CPU-only semantic embeddings (FastEmbed ONNX + pgvector HNSW) for Indonesian & English Hybrid Search, Similar Assets, Duplicate Radar, Auto-Suggest, and Column Search at $0 API cost.',
    category: 'AI & Search',
    readMinutes: 6,
    tags: ['vector', 'paradedb', 'pgvector', 'hnsw', 'bm25', 'rrf', 'hybrid search', 'fastembed', 'onnx', 'duplicates', 'auto-suggest', 'backfill'],
    sections: [
      {
        id: 'vector-architecture',
        title: '1. Zero-External-AI Architecture (ParadeDB + FastEmbed CPU)',
        body: [
          'LensaData runs semantic search **100% locally inside your own infrastructure** — metadata never leaves your network to OpenAI, Gemini, or any external LLM API, and **no GPU is required**.',
          '- **Embedding Engine:** `fastembed` (ONNX Runtime on CPU) inside `ingestion-worker`, using `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2` (384 dimensions, multilingual **Indonesian + English**, ~241 MB cached in `/data/models`).',
          '- **Vector Storage & Index:** Stored directly inside the single **ParadeDB PostgreSQL 17** database via `pgvector` with cosine **HNSW** indexes alongside `pg_search` (**BM25**) and `pg_trgm` trigram GIN indexes.',
          '- **Graceful Degradation:** Setting `VECTOR_SEARCH_ENABLED=false` (or if the embedding worker is temporarily unreachable past the 1.5 s query timeout) automatically falls back to pure BM25 lexical search with zero downtime.',
        ].join('\n\n'),
        callout: {
          tone: 'tip',
          title: 'Measured Production Performance (84,366 Vectors)',
          body: 'On a real catalog of 1,926 assets, 172 tags, and 82,268 columns, Hybrid Ctrl+K completes in ~31–42 ms, full-stack peak RAM stays around ~1.60 GiB (ingestion-worker ~736 MiB with <1 MiB drift), and total DB size including HNSW indexes is ~418 MB (~4 KB/column).',
        },
      },
      {
        id: 'vector-features',
        title: '2. Five Semantic Capabilities Included Out of the Box',
        table: {
          headers: ['Feature', 'Where to Use It', 'How It Works'],
          rows: [
            ['Hybrid Search (BM25 + RRF)', 'Ctrl+K & /explore', 'Runs BM25 lexical match and pgvector cosine search in parallel, fusing rankings with Reciprocal Rank Fusion (RRF)'],
            ['Similar Assets', 'Asset Detail → Overview', 'Finds conceptually related tables across schemas/domains using cosine similarity while respecting domain RBAC'],
            ['Duplicate & Redundancy Radar', '/governance/duplicates', 'Surfaces candidate redundant tables (≥ 88% vector similarity + column overlap ratio, excluding direct lineage pairs)'],
            ['1-Click Auto-Suggest', 'Asset Detail (Glossary & Tags)', 'Recommends matching Business Glossary terms and Tags (≥ 0.72 cosine similarity) that feed into the approval workflow'],
            ['Semantic Column Search', '/explore → Columns tab', 'Finds columns across 80k+ columns by business meaning (e.g. searching "nomor hp pelanggan" surfaces `msisdn_no` / `cust_phone`)'],
          ],
        },
      },
      {
        id: 'vector-backfill',
        title: '3. Initial Backfill & Incremental Sync Operations',
        body: [
          '1. Open **Settings → Diagnostics → Local Vector Embeddings** to check vector coverage for Assets, Columns, Glossary Terms, and Tags.',
          '2. Click **Run Backfill** once after initial ingestion to embed all existing records via the asynchronous River `embed_sync` job (live active/last job progress is shown directly in the panel).',
          '3. All subsequent ingestion runs are **incremental**: each row stores a SHA-256 `embedding_text_hash`, so unchanged rows are automatically skipped.',
        ].join('\n'),
        codeBlock: {
          label: 'Vector engine environment variables (.env)',
          language: 'env',
          code: `VECTOR_SEARCH_ENABLED=true
EMBEDDING_MODEL=sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2
EMBEDDING_CACHE_DIR=/data/models
OMP_NUM_THREADS=2`,
        },
      },
    ],
  },
  {
    slug: 'operations-sizing-backup',
    title: 'Production Sizing, Kubernetes & Backup Runbook',
    summary:
      'Telemetry-based Docker and Kubernetes resource sizing, mandatory ParadeDB /dev/shm and Nginx CoreDNS settings, and ParadeDB + uploads backup/restore procedures.',
    category: 'Operations',
    readMinutes: 7,
    tags: ['operations', 'docker', 'kubernetes', 'k8s', 'sizing', 'resources', 'shm', 'backup', 'restore', 'pg_dump', 'production'],
    sections: [
      {
        id: 'ops-sizing',
        title: '1. Recommended Host & Cluster Sizing',
        body: 'Sized directly from live telemetry on ParadeDB pg17 + FastEmbed CPU with 84,366 vectors (~1.60 GiB peak RAM across all 5 containers):',
        table: {
          headers: ['Tier', 'Catalog Scale', 'Total Host / Node Spec', 'Vector Search'],
          rows: [
            ['Small / Dev / Pilot', '< 50k columns', '2 vCPU · 4 GiB RAM · 20 GiB SSD', 'Enabled (or 2 GiB RAM BM25-only)'],
            ['Recommended Production', '50k – 250k columns', '4 vCPU · 8 GiB RAM · 50 GiB SSD', 'Enabled (FastEmbed CPU + HNSW)'],
            ['Large Enterprise', '250k – 1M+ columns (1,000+ users)', '8 vCPU · 16 GiB RAM · 100+ GiB SSD', 'Enabled (2× API & Frontend HA)'],
          ],
        },
      },
      {
        id: 'ops-k8s-table',
        title: '2. Per-Service Kubernetes Requests, Limits & Critical Config',
        table: {
          headers: ['Service', 'Replicas', 'CPU (req / lim)', 'RAM (req / lim)', 'Storage & Required Settings'],
          rows: [
            ['postgres (ParadeDB 0.28.4-pg17)', '1', '500m / 2000m', '1Gi / 2Gi–4Gi', 'PVC 30–50 GiB SSD + emptyDir Memory `/dev/shm` 512Mi'],
            ['ingestion-worker (Python)', '1–2', '500m / 2000m–4000m', '1Gi / 1.5Gi–2Gi', 'PVC `/data/models` 2 GiB + `OMP_NUM_THREADS=2`'],
            ['api (Go Control Plane)', '2 (HA)', '100m / 500m', '128Mi / 512Mi', 'Mount `/data/uploads` (PVC RWX when replicas > 1)'],
            ['job-worker (Go River)', '1–2', '100m / 500m', '128Mi / 256Mi', 'Mount `/data/uploads` (RWX for dbt uploads)'],
            ['frontend (Nginx SPA)', '2 (HA)', '50m / 200m', '64Mi / 128Mi', 'Set `NGINX_RESOLVER` (CoreDNS IP) & `API_UPSTREAM`'],
          ],
        },
        callout: {
          tone: 'warning',
          title: 'Two Mandatory Kubernetes Settings',
          body: '1) Always mount a 512Mi Memory emptyDir at /dev/shm on the ParadeDB pod (Docker default 64 MiB can fail large HNSW index builds with SQLSTATE 53100). 2) Override NGINX_RESOLVER on the frontend container to your cluster CoreDNS IP (e.g. kube-dns.kube-system.svc.cluster.local or 10.96.0.10) — the default 127.0.0.11 is Docker Compose DNS only.',
        },
      },
      {
        id: 'ops-backup-restore',
        title: '3. Database & Uploads Backup / Restore Runbook',
        body: 'Because LensaData uses a **Single-DB ParadeDB** architecture, disaster recovery only requires backing up **PostgreSQL** and the **`/data/uploads`** volume (PDF/ERD docs & uploaded dbt artifacts). The `/data/models` cache can always be re-downloaded or re-cached.',
        codeTabs: [
          {
            id: 'backup-docker',
            label: 'Backup (Docker Compose)',
            summary: 'Run daily via cron or your backup orchestrator to create a compressed custom-format PostgreSQL dump plus an archive of uploaded documentation files.',
            language: 'bash',
            code: `# 1. Logical backup of ParadeDB PostgreSQL 17 (custom format, compressed)
TIMESTAMP=$(date +%Y%m%d-%H%M%S)
docker compose -f deploy/docker-compose.yaml --env-file .env exec -T postgres \\
  pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc --no-owner > "lensadata-$TIMESTAMP.dump"

# 2. Backup uploaded documentation files (/data/uploads)
docker compose -f deploy/docker-compose.yaml --env-file .env exec -T api \\
  tar -czf - -C /data/uploads . > "lensadata-uploads-$TIMESTAMP.tar.gz"`,
          },
          {
            id: 'restore-docker',
            label: 'Restore (Docker Compose)',
            summary: 'Stop API & workers before restoring so active connections and River jobs do not conflict during pg_restore.',
            language: 'bash',
            code: `# 1. Stop API and workers (keep postgres running)
docker compose -f deploy/docker-compose.yaml --env-file .env stop api job-worker ingestion-worker

# 2. Restore database dump (clean + recreate objects)
docker compose -f deploy/docker-compose.yaml --env-file .env exec -T postgres \\
  pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists --no-owner < lensadata-backup.dump

# 3. Restore uploaded documentation files
docker compose -f deploy/docker-compose.yaml --env-file .env run --rm -T api \\
  tar -xzf - -C /data/uploads < lensadata-uploads-backup.tar.gz

# 4. Run idempotent migrations and start services
docker compose -f deploy/docker-compose.yaml --env-file .env run --rm migrate
docker compose -f deploy/docker-compose.yaml --env-file .env up -d`,
          },
        ],
      },
      {
        id: 'ops-checklist',
        title: '4. Production Readiness Checklist',
        body: 'Verify every item before exposing LensaData to production users:',
        checklist: [
          'APP_ENV=production, AUTH_MODE=oidc, COOKIE_SECURE=true, and separate 32-byte SESSION_SECRET & SECRETS_ENCRYPTION_KEY are configured.',
          'ParadeDB container/pod has shm_size / /dev/shm >= 512Mi and persistent SSD storage.',
          'NGINX_RESOLVER and API_UPSTREAM are configured for your target environment (Docker Compose vs Kubernetes CoreDNS).',
          'At least one non-privileged Default Role is set under Settings → Roles & Permissions (or admin onboarding workflow is ready).',
          'Initial Local Vector Backfill completed under Settings → Diagnostics and daily pg_dump + /data/uploads backups are scheduled.',
          'ALERT_WEBHOOK_URL is configured and verified with a PII Masking Gap scan.',
        ],
      },
    ],
  },
]
