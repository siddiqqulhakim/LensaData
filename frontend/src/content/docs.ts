export type DocCategory = 'Security & Auth' | 'Ingestion' | 'Governance'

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

export const DOC_CATEGORIES: DocCategory[] = ['Security & Auth', 'Ingestion', 'Governance']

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
          '- **New SSO users** are auto-provisioned (`auth_provider = "oidc"`, `is_active = true`) with **zero role bindings** (default-deny for Catalog/Admin; public Marketplace remains accessible until an admin assigns roles under **Settings → Users**).',
          '- **Pre-provisioned active users** (created by an admin before first login) automatically link their `oidc_subject` on first SSO sign-in.',
          '- **Placeholder guard:** `@placeholder.local` accounts generated by dbt `data_owner` sync are **never** auto-merged with real SSO users (`account_conflict`).',
          '- **Audit trail:** `auth.oidc_login`, `auth.oidc_login_failed`, `auth.oidc_provisioned`, and `auth.logout` are written to `audit_logs` without ever logging `code`, `id_token`, `access_token`, or `client_secret`.',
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
          '2. Enter Account Identifier, Warehouse, Role, User, and either **Password** or **RSA Private Key (PEM)** credentials. Secrets are encrypted at rest with AES-256-GCM using `SESSION_SECRET`.',
          '3. Click **Test Connection** to run the live capability probe (`semantic_views`, `policy_references`, `grants`, `access_history`, `internal_marketplace`). Missing privileges produce graceful warnings rather than failing the entire run.',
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
        title: '3. Data Product Marketplace',
        body: 'The **Marketplace** (`/marketplace`) provides a curated, consumer-safe storefront of Snowflake Data Products with **Overview**, **Assets**, **Data Dictionary**, **Quick Start Queries**, **Sample Data** (PII-redacted), **DQ Metrics**, and **Lineage**. Technical internals such as raw DDL, compiled dbt code, and raw role grants are intentionally excluded from consumer Marketplace responses.',
      },
    ],
  },
]
