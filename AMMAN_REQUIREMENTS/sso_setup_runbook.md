# LensaData — SSO / OIDC Setup Runbook (Production)

> **Cakupan:** Panduan registrasi aplikasi dan konfigurasi `.env` untuk mengaktifkan Single Sign-On (OIDC Authorization Code + PKCE S256 + JWKS) di LensaData menggunakan **Microsoft Entra ID**, **Keycloak**, **Google Workspace**, atau IdP korporat OIDC standar lainnya.

---

## 1. Arsitektur Direkomendasikan & Klarifikasi Snowflake Custom OAuth

- **Rekomendasi Utama:** Hubungkan LensaData langsung ke **IdP korporat (Microsoft Entra ID / Okta / Keycloak / Google Workspace)** melalui **OpenID Connect (OIDC) Authorization Code + PKCE (`S256`)** — yaitu IdP **yang sama** dengan yang memfederasi Snowflake SAML SSO. Pengguna merasakan pengalaman *true SSO* lintas Snowflake & LensaData tanpa login ganda.
- **Klarifikasi Snowflake Custom OAuth (`CREATE SECURITY INTEGRATION TYPE=OAUTH`):**
  Snowflake Custom OAuth adalah **OAuth 2.0** untuk memperoleh access token guna mengeksekusi SQL terhadap Snowflake, **bukan** Identity Provider OIDC standar (tidak menerbitkan `id_token` bertanda tangan JWKS dengan discovery `/.well-known/openid-configuration`). Oleh karena itu, autentikasi aplikasi web LensaData direkomendasikan melalui IdP korporat OIDC.

---

## 2. Pengaturan Umum (Semua Provider)

| Parameter | Nilai |
|---|---|
| **Grant / Flow** | Authorization Code + PKCE (`S256`) |
| **Redirect URI (Callback)** | `https://<domain-lensadata>/api/v1/auth/callback` (lokal: `http://localhost:3000/api/v1/auth/callback`) |
| **Scopes default** | `openid profile email` |
| **Client Authentication** | `client_secret_post` (form body `client_id` + `client_secret` + `code_verifier`) |
| **Supported JWS Algorithms** | `RS256`, `RS384`, `RS512`, `ES256`, `ES384`, `ES512` (otomatis refresh JWKS saat rotasi `kid`) |

### Catatan Reverse Proxy & TLS Terminator
`frontend/nginx.conf` sudah meneruskan header `Host`, `X-Real-IP`, `X-Forwarded-For`, dan `X-Forwarded-Proto`. Namun jika LensaData berjalan di balik **external TLS terminator / Load Balancer** (ALB, Cloudflare, Ingress NGINX, Azure App Gateway), **wajib** set `OIDC_REDIRECT_URI` secara eksplisit di `.env` menggunakan skema `https://` publik (jangan mengandalkan `$scheme` internal container).

---

## 3. Panduan per Identity Provider

### A. Microsoft Entra ID (Azure AD)
1. Buka **Microsoft Entra admin center → App registrations → New registration**.
   - **Supported account types:** *Single tenant* (sangat disarankan agar claim `iss` cocok persis dengan discovery document).
   - **Redirect URI (Web):** `https://<domain-lensadata>/api/v1/auth/callback`.
2. Buat Client Secret di **Certificates & secrets** (simpan ke secret manager, jangan commit ke git).
3. Di **Token configuration → Add optional claim (ID):** tambahkan `email` (dan `groups` bila ingin sync `idp_groups` untuk RBAC).
   - *Catatan:* LensaData otomatis fallback ke `preferred_username` / `upn` bila `email` kosong, dan tidak menolak token Entra ID yang menghilangkan claim `email_verified`.
4. Isi `.env`:
   ```env
   OIDC_PROVIDER_NAME=Microsoft Entra ID
   OIDC_ISSUER=https://login.microsoftonline.com/<TENANT_ID>/v2.0
   OIDC_CLIENT_ID=<APPLICATION_CLIENT_ID>
   OIDC_CLIENT_SECRET=<CLIENT_SECRET>
   OIDC_REDIRECT_URI=https://<domain-lensadata>/api/v1/auth/callback
   OIDC_SCOPES=openid profile email
   OIDC_EMAIL_CLAIM=email
   OIDC_NAME_CLAIM=name
   OIDC_GROUPS_CLAIM=groups
   OIDC_LOGOUT_URL=https://login.microsoftonline.com/<TENANT_ID>/oauth2/v2.0/logout
   OIDC_ALLOWED_DOMAINS=amman.co.id
   ```

### B. Keycloak
1. Buka **Clients → Create client** pada realm korporat:
   - **Client type:** `OpenID Connect`
   - **Client authentication:** `On` (confidential client) + **Standard flow** aktif + **PKCE Code Challenge Method:** `S256`
   - **Valid redirect URIs:** `https://<domain-lensadata>/api/v1/auth/callback`
2. (Opsional) Tambahkan *Client Scope / Protocol Mapper* bertipe **Group Membership** dengan *Token Claim Name* = `groups` dan *Add to ID token* = `ON`.
3. Isi `.env`:
   ```env
   OIDC_PROVIDER_NAME=Keycloak SSO
   OIDC_ISSUER=https://<keycloak-host>/realms/<realm>
   OIDC_CLIENT_ID=<client-id>
   OIDC_CLIENT_SECRET=<client-secret>
   OIDC_REDIRECT_URI=https://<domain-lensadata>/api/v1/auth/callback
   OIDC_SCOPES=openid profile email
   OIDC_EMAIL_CLAIM=email
   OIDC_NAME_CLAIM=name
   OIDC_GROUPS_CLAIM=groups
   OIDC_LOGOUT_URL=https://<keycloak-host>/realms/<realm>/protocol/openid-connect/logout
   OIDC_ALLOWED_DOMAINS=amman.co.id
   ```

### C. Google Workspace / Google Identity
1. Buka **Google Cloud Console → APIs & Services → Credentials → Create OAuth client ID (Web application)**.
   - **Authorized redirect URIs:** `https://<domain-lensadata>/api/v1/auth/callback`.
2. **WAJIB set `OIDC_ALLOWED_DOMAINS`** (mis. `amman.co.id`) agar akun `@gmail.com` publik ditolak otomatis.
3. Google OIDC standar tidak menerbitkan claim `groups` di `id_token` dan tidak menyediakan `end_session_endpoint`; biarkan `OIDC_GROUPS_CLAIM` dan `OIDC_LOGOUT_URL` kosong.
4. Isi `.env`:
   ```env
   OIDC_PROVIDER_NAME=Google Workspace
   OIDC_ISSUER=https://accounts.google.com
   OIDC_CLIENT_ID=<google-client-id>.apps.googleusercontent.com
   OIDC_CLIENT_SECRET=<google-client-secret>
   OIDC_REDIRECT_URI=https://<domain-lensadata>/api/v1/auth/callback
   OIDC_SCOPES=openid profile email
   OIDC_EMAIL_CLAIM=email
   OIDC_NAME_CLAIM=name
   OIDC_GROUPS_CLAIM=
   OIDC_LOGOUT_URL=
   OIDC_ALLOWED_DOMAINS=amman.co.id
   ```

---

## 4. Template `.env` Produksi (Fail-Closed)

```env
APP_ENV=production
AUTH_MODE=oidc
COOKIE_SECURE=true
SESSION_SECRET=<minimal-32-byte-hex-acak>
SESSION_TTL_HOURS=12
INGESTION_SERVICE_TOKEN=<minimal-24-byte-hex-acak>

OIDC_PROVIDER_NAME=Snowflake SSO
OIDC_ISSUER=https://...
OIDC_CLIENT_ID=...
OIDC_CLIENT_SECRET=...
OIDC_REDIRECT_URI=https://<domain-lensadata>/api/v1/auth/callback
OIDC_SCOPES=openid profile email
OIDC_LOGOUT_URL=
OIDC_EMAIL_CLAIM=email
OIDC_NAME_CLAIM=name
OIDC_GROUPS_CLAIM=
OIDC_ALLOWED_DOMAINS=amman.co.id
```

> **Fail-closed guarantee:** Jika `APP_ENV != "development"` dan `AUTH_MODE` diisi `dev` atau `both`, backend API akan **menolak startup**. Endpoint `/api/v1/auth/dev-users` dan `/api/v1/auth/dev-login` selalu mengembalikan `404`.

---

## 5. Kebijakan Provisioning & Keamanan Akun

- **User SSO Baru:** Di-provision otomatis (`auth_provider = 'oidc'`, `is_active = true`) **tanpa role binding**. User tetap dapat mengakses Marketplace `public`, sedangkan Catalog / Quality / Governance / Ingestion / Admin tetap `403 Forbidden` sampai admin menetapkan role di **Settings → Users**.
- **Pre-provisioned Active User:** Jika email aktif non-placeholder sudah dibuat admin sebelum login pertama, `oidc_subject` otomatis ditautkan pada login pertama.
- **Placeholder Guard:** Akun `@placeholder.local` (hasil sinkronisasi `data_owner` dbt) **tidak pernah** di-auto-merge dengan user SSO nyata (`account_conflict`).
- **Audit Trail:** Seluruh event login/gagal/provisioning/logout tercatat di `audit_logs` (`auth.oidc_login`, `auth.oidc_login_failed`, `auth.oidc_provisioned`, `auth.logout`) tanpa pernah mencatat `code`, `id_token`, `access_token`, atau `client_secret`.

---

## 6. Checklist Verifikasi Go-Live

- [ ] `GET https://<domain>/api/v1/auth/providers` mengembalikan `{"dev_enabled": false, "oidc_enabled": true, "oidc_provider_name": "..."}`.
- [ ] `GET https://<domain>/api/v1/auth/dev-users` dan `POST https://<domain>/api/v1/auth/dev-login` mengembalikan `404`.
- [ ] Klik **"Sign in with ..."** di `/login` → redirect ke IdP → kembali ke `/api/v1/auth/callback` → cookie `lensadata_session` berflag `HttpOnly; Secure; SameSite=Lax` terpasang.
- [ ] `GET /api/v1/me` menampilkan profil user dengan `auth_provider: "oidc"` dan `permissions: []` untuk user baru.
- [ ] Coba login dengan email di luar `OIDC_ALLOWED_DOMAINS` → diarahkan ke `/login?error=unauthorized_domain` dan tercatat di `audit_logs`.
- [ ] Nonaktifkan user di **Settings → Users** → login ulang ditolak (`inactive_user`).
- [ ] Klik **Sign out** → cookie terhapus, tercatat `auth.logout` di `audit_logs`, dan (jika `OIDC_LOGOUT_URL` diisi) mengarah ke logout IdP.
