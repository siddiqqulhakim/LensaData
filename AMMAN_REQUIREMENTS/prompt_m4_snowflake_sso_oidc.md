# Prompt Eksekusi — LensaData Milestone 4: Snowflake SSO / OIDC Interface & Mock Verification

> **Dokumen acuan:** `AMMAN_REQUIREMENTS/requirements.md` (§7 — Milestone 4).
> **Prasyarat:** Milestone 0–3 (`00021`–`00024`) sudah selesai dan lulus test.
> **Menutup kebutuhan:** **#9 (arsitektur, kode, & automated test siap produksi)**.
>
> **Keputusan terkunci (tidak perlu ditanyakan ulang):**
> - **Skip konfigurasi live IdP pada run otonom!** Bangun seluruh interface OIDC Authorization Code + PKCE + JWKS validation, provisioning user, UI tombol SSO, runbook konfigurasi IdP, dan **uji penuh menggunakan mock OIDC server (`httptest`)**.
> - User SSO baru masuk **tanpa role binding** (tetap bisa melihat Marketplace `public` di M5, Catalog tetap `403` sampai admin menetapkan role).
> - User **placeholder** (`@placeholder.local`) dari sync `data_owner` dbt **tidak boleh** di-auto-merge dengan user SSO nyata.
> - Dev login tetap **fail-closed** (`APP_ENV=development` exact match).

---

## 1. Aturan Wajib & Konvensi Repo

1. **Jangan meminta/menulis secret IdP nyata** (`OIDC_CLIENT_SECRET`) di kode, migrasi, log, atau `.env` yang ter-commit. Hanya tambahkan placeholder kosong yang terdokumentasi di `.env.example`.
2. **Jangan pernah log** `code`, `id_token`, `access_token`, `refresh_token`, atau `client_secret`.
3. **OpenAPI tunggal:** perbarui `api/openapi.yaml` lalu jalankan `cd frontend && npm run generate:api`.
4. **sqlc:** jalankan `sqlc generate` dari `backend/db` setelah mengubah SQL query.
5. **Compat backward:** saat `APP_ENV=development` dan `AUTH_MODE=dev` (default lokal saat ini), seluruh alur dev-login & automated test lama harus tetap berjalan 100%.
6. **Nuke Assets:** tambahkan `auth_oauth_states` ke `NukeAssetsTx` (`backend/internal/httpapi/nuke.go`) dan `TestNukeAssetsTx_Rollback`.

---

## 2. Konfigurasi Env (`backend/internal/config/config.go` & `.env.example`)

Tambahkan field baru pada `config.Config`:
- `AuthMode` (`AUTH_MODE`, default: `"dev"` saat `APP_ENV=development`, wajib `"oidc"` saat `APP_ENV!=development`). Nilai valid: `dev | oidc | both`.
- `OIDCProviderName` (`OIDC_PROVIDER_NAME`, default `"Snowflake SSO"`).
- `OIDCIssuer` (`OIDC_ISSUER`)
- `OIDCClientID` (`OIDC_CLIENT_ID`)
- `OIDCClientSecret` (`OIDC_CLIENT_SECRET`)
- `OIDCRedirectURI` (`OIDC_REDIRECT_URI`)
- `OIDCScopes` (`OIDC_SCOPES`, default `"openid profile email"`)
- `OIDCLogoutURL` (`OIDC_LOGOUT_URL`, opsional)
- `OIDCEmailClaim` (`OIDC_EMAIL_CLAIM`, default `"email"`)
- `OIDCNameClaim` (`OIDC_NAME_CLAIM`, default `"name"`)
- `OIDCGroupsClaim` (`OIDC_GROUPS_CLAIM`, opsional)
- `OIDCAllowedDomains` (`OIDC_ALLOWED_DOMAINS`, comma-separated, opsional)

Helper di `config.Config`:
- `DevAuthEnabled() bool` → `c.IsDev() && (c.AuthMode == "dev" || c.AuthMode == "both")`
- `OIDCAuthEnabled() bool` → `c.AuthMode == "oidc" || c.AuthMode == "both"`
- Validasi startup fail-fast: bila `OIDCAuthEnabled()` bernilai true, `OIDCIssuer`, `OIDCClientID`, dan `OIDCRedirectURI` wajib tidak kosong (dan valid URL). Bila `APP_ENV != "development"` dan `AuthMode` mengandung `dev`, tolak startup (fail-closed!).

---

## 3. Database — Migrasi `00025_auth_oidc_sessions.sql`

Buat `backend/db/migrations/00025_auth_oidc_sessions.sql` (idempotent + `-- +goose Down`):

```sql
CREATE TABLE IF NOT EXISTS auth_oauth_states (
    state TEXT PRIMARY KEY,
    nonce TEXT NOT NULL,
    code_verifier TEXT NOT NULL,
    return_to TEXT NOT NULL DEFAULT '/',
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_auth_oauth_states_expires_at
    ON auth_oauth_states (expires_at);

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS auth_provider TEXT NOT NULL DEFAULT 'local',
    ADD COLUMN IF NOT EXISTS last_login_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS idp_groups TEXT[] NOT NULL DEFAULT '{}';

CREATE UNIQUE INDEX IF NOT EXISTS uq_users_oidc_subject
    ON users (oidc_subject) WHERE oidc_subject IS NOT NULL;
```

---

## 4. Backend Go — OIDC Client, PKCE, JWKS & HTTP Handlers

Gunakan library standar Go (`crypto/rsa`, `crypto/ecdsa`, `crypto/sha256`, `encoding/base64`, `net/http`) **atau** dependensi ringan tepercaya yang kompatibel Go 1.24 (mis. `github.com/coreos/go-oidc/v3` + `golang.org/x/oauth2` — jika build Docker offline/sandbox tidak ada jaringan, implementasikan verifier OIDC/JWKS/PKCE murni menggunakan stdlib Go agar nol ketergantungan eksternal baru!). **Utamakan cek apakah Go module proxy tersedia di Docker; stdlib verifier sangat ringan dan mudah di-unit-test dengan `httptest`.**

### 4.1 `backend/internal/auth/oidc.go`
- Discovery loader (cache dokumen `/.well-known/openid-configuration` + refresh).
- JWKS cache (refresh otomatis saat `kid` tidak ditemukan, batas minimal refresh interval anti-DoS).
- `GeneratePKCE()` → `(verifier, challengeS256)`.
- `ValidateReturnTo(raw string) string` → hanya izinkan path relatif diawali `/` (tolak `//`, `http:`, `https:`, backslash `\`); fallback `"/"`.
- `VerifyIDToken(ctx, rawToken, expectedNonce)` → cek signature (RS256/ES256), `iss`, `aud`, `exp`, `nbf`, `nonce`, ekstrak `sub`, email, name, `email_verified`, `groups[]`.
- `IsEmailDomainAllowed(email, allowedDomains)` (case-insensitive).

### 4.2 Query `sqlc` (`backend/db/queries/auth_oidc.sql`)
- `CreateOAuthState`, `ConsumeOAuthState` (`DELETE FROM auth_oauth_states WHERE state = @state AND expires_at > now() RETURNING ...` — atomic single-use anti-replay!), `DeleteExpiredOAuthStates`.
- `GetUserByOIDCSubject`
- `GetActiveNonPlaceholderUserByEmail` (`lower(email) = lower(@email) AND email NOT LIKE '%@placeholder.local'`)
- `LinkUserOIDCSubject`
- `CreateOIDCUser` (`auth_provider='oidc'`, `is_active=true`, tanpa binding)
- `UpdateUserLoginMeta` (`last_login_at = now()`, `display_name`, `idp_groups`)

Jalankan `sqlc generate` dari `backend/db`.

### 4.3 HTTP Endpoints (`backend/internal/httpapi/auth_oidc.go`, `routes.go`)
1. `GET /api/v1/auth/providers` (publik):
   ```json
   {
     "dev_enabled": true,
     "oidc_enabled": false,
     "oidc_provider_name": "Snowflake SSO"
   }
   ```
2. `GET /api/v1/auth/dev-users` (dev-only; alias baru dari perilaku lama `GET /api/v1/auth/login` saat `AUTH_MODE=dev` — tetap 404 saat `DevAuthEnabled()==false`).
3. `GET /api/v1/auth/login`:
   - Bila `OIDCAuthEnabled()`: buat `state`, `nonce`, PKCE, simpan ke `auth_oauth_states` (TTL 10 menit), bersihkan state kadaluarsa, redirect `302` ke authorization endpoint IdP (`response_type=code`, `code_challenge_method=S256`).
   - Bila hanya `DevAuthEnabled()` (OIDC mati): pertahankan perilaku lama (return daftar dev users) agar kompatibel penuh dengan semua test Fase 0–4D!
   - Bila keduanya mati: `404`.
4. `GET /api/v1/auth/callback`:
   - Bila `!OIDCAuthEnabled()` → `404`.
   - Jika IdP mengembalikan `?error=...` → redirect `/login?error=idp_error` (tanpa bocor detail mentah).
   - Konsumsi `state` secara atomik (`ConsumeOAuthState`). Bila hilang/expired → redirect `/login?error=invalid_state` (atau `401` JSON jika `Accept: application/json`).
   - Tukar `code` + `code_verifier` ke `token_endpoint`.
   - Verifikasi ID Token (`VerifyIDToken`). Gagal → audit `auth.oidc_login_failed` + `/login?error=token_invalid`.
   - Cek `OIDCAllowedDomains`. Gagal → audit `auth.oidc_login_failed` + `/login?error=unauthorized_domain`.
   - Upsert user (transaksi):
     - Cari by `oidc_subject`. Jika nonaktif (`!is_active`) → audit + `/login?error=inactive_user`.
     - Jika belum ketemu, cari `GetActiveNonPlaceholderUserByEmail`. Jika ada dan `oidc_subject` kosong → tautkan (`LinkUserOIDCSubject`). Jika email ternyata milik `@placeholder.local` → jangan merge; buat error/user aman sesuai constraint unik (redirect `/login?error=account_conflict` + audit warning).
     - Jika benar-benar user baru → `CreateOIDCUser` (tanpa role binding) + audit `auth.oidc_provisioned`.
   - Set cookie sesi HMAC (`HttpOnly`, `SameSite=Lax`, `Secure` bila `COOKIE_SECURE=true`), audit `auth.oidc_login`, redirect `302` ke `return_to`.
5. `POST /api/v1/auth/logout`: hapus cookie sesi, audit `auth.logout`, kembalikan `200 {"ok": true, "logout_url": "..."}` (diisi `OIDCLogoutURL` bila dikonfigurasi).
   > **Breaking-change check:** sebelumnya `handleLogout` (`backend/internal/httpapi/handlers.go:165`) mengembalikan `204 No Content`. Perbarui `api/openapi.yaml`, `frontend/src/api/client.ts` (tangani body JSON `200` maupun `204` secara defensif), serta test integrasi lama yang mengecek status `204` pada `/auth/logout`!
6. Perbarui `api/openapi.yaml` + jalankan `cd frontend && npm run generate:api`.
7. Perbarui `nuke.go` untuk menghapus `auth_oauth_states`.

---

## 5. Frontend React (`frontend/src/pages/login.tsx` & `api/client.ts`)

1. Tambah `api.authProviders()` (`GET /api/v1/auth/providers`) dan `api.devUsers()` (`GET /api/v1/auth/dev-users`).
2. Di `LoginPage`:
   - Jika `oidc_enabled`: tampilkan tombol utama **"Sign in with {oidc_provider_name}"** yang melakukan navigasi penuh ke `/api/v1/auth/login?return_to=<relative_path>`.
   - Jika `dev_enabled`: **WAJIB** panggil `api.devUsers()` (`GET /api/v1/auth/dev-users`), **BUKAN** `/api/v1/auth/login` (supaya mode `AUTH_MODE=both` tidak terkena redirect `302` OIDC!), lalu tampilkan section dev user picker (dengan separator *"or continue in development mode"* bila keduanya aktif).
   - Tangani query `?error=invalid_state|token_invalid|unauthorized_domain|inactive_user|account_conflict|idp_error` dengan alert ramah.
3. Update `logout()` di `AuthProvider` agar jika response mengembalikan `logout_url`, browser dapat mengarah ke logout IdP.

---

## 6. Dokumentasi Runbook SSO (`AMMAN_REQUIREMENTS/sso_setup_runbook.md`)

Tulis panduan singkat siap pakai untuk tim IAM/Snowflake saat go-live nanti:
- **Arsitektur direkomendasikan:** OIDC Authorization Code + PKCE ke IdP korporat (Entra ID / Okta / Keycloak) yang **sama** dengan federasi Snowflake SAML SSO.
- **Klarifikasi Snowflake Custom OAuth (`CREATE SECURITY INTEGRATION TYPE=OAUTH`):** jelaskan secara eksplisit bahwa Snowflake Custom OAuth adalah OAuth 2.0 untuk akses SQL Snowflake dan **bukan** IdP OIDC standar (tidak menerbitkan `id_token` bertanda tangan JWKS), sehingga integrasi aplikasi web LensaData direkomendasikan melalui IdP korporat OIDC.
- Daftar Redirect URI, Scopes, dan Claim Mapping. Catat bahwa `frontend/nginx.conf` sudah meneruskan `Host`/`X-Forwarded-Proto`, namun di balik TLS terminator eksternal `OIDC_REDIRECT_URI` wajib diset eksplisit di `.env` (bukan dirakit dari `$scheme` Nginx internal).
- Cara mengisi `.env` produksi (`APP_ENV=production`, `AUTH_MODE=oidc`, `COOKIE_SECURE=true`, `OIDC_*`).
- Checklist verifikasi setelah IdP live.

---

## 7. Pengujian & Verifikasi (Wajib Lulus)

1. **Unit test (`backend/internal/auth/oidc_test.go`):**
   - `GeneratePKCE`, `ValidateReturnTo` (tolak `//evil.com`, `https://evil.com`, `\evil`), `IsEmailDomainAllowed`.
   - `VerifyIDToken` dengan RSA keypair & mock JWKS (valid, expired, wrong `iss`, wrong `aud`, wrong `nonce`, tampered signature).
2. **Integration test (`backend/internal/integration/m4_oidc_auth_test.go`) dengan mock OIDC server (`httptest.NewServer`):**
   - `GET /auth/providers` mengembalikan flag akurat.
   - Flow penuh `/auth/login` → mock authorize → `/auth/callback` → cookie sesi valid → `/api/v1/me` mengembalikan user baru (`auth_provider='oidc'`, `permissions: []`).
   - State replay / state salah ditolak dan tidak membuat sesi.
   - Email domain tidak diizinkan ditolak & tercatat di `audit_logs`.
   - User nonaktif (`is_active=false`) ditolak.
   - Placeholder `@placeholder.local` tidak di-auto-merge.
   - `APP_ENV=production` + `AUTH_MODE=oidc` menolak dev login (`404`).
   - `TestNukeAssetsTx_Rollback` membersihkan `auth_oauth_states`.
3. **Frontend (`npm run lint && npx tsc --noEmit && npm run build` di Docker):** 0 error lint, build bersih.
4. **Regression check:** jalankan seluruh test suite lama dengan `AUTH_MODE=dev` untuk memastikan tidak ada regresi.

---

## 8. Checklist DoD

- [ ] Migrasi `00025_auth_oidc_sessions.sql` bersih (up/down).
- [ ] `sqlc generate`, `openapi.yaml` + `schema.d.ts`, `nuke.go`, `.env.example` sinkron.
- [ ] Mock OIDC server integration tests lulus 100% tanpa butuh live IdP.
- [ ] Runbook `AMMAN_REQUIREMENTS/sso_setup_runbook.md` selesai.
- [ ] UI `/login` mendukung mode `dev`, `oidc`, dan `both` dengan pesan error ramah.
- [ ] Perbarui status M4 di `AMMAN_REQUIREMENTS/requirements.md` dan catat di `MEMORY.md`.
