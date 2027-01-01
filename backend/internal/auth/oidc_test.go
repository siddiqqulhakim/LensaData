package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestGeneratePKCE(t *testing.T) {
	v1, c1, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	v2, _, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE 2: %v", err)
	}
	if len(v1) < 43 {
		t.Fatalf("verifier length = %d, want >= 43", len(v1))
	}
	if v1 == v2 {
		t.Fatalf("expected distinct PKCE verifiers")
	}
	sum := sha256.Sum256([]byte(v1))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if c1 != want {
		t.Fatalf("challenge = %q, want %q", c1, want)
	}
}

func TestValidateReturnTo(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "/"},
		{"/", "/"},
		{"/marketplace", "/marketplace"},
		{"/marketplace/gzu0z6f8qn?tab=dictionary", "/marketplace/gzu0z6f8qn?tab=dictionary"},
		{"//evil.com", "/"},
		{"//evil.com/path", "/"},
		{"https://evil.com", "/"},
		{"http://evil.com/login", "/"},
		{"/\\evil.com", "/"},
		{"\\evil", "/"},
		{"javascript:alert(1)", "/"},
		{"/ok\r\nSet-Cookie: bad=1", "/"},
		{"relative/no-leading-slash", "/"},
	}
	for _, tc := range cases {
		if got := ValidateReturnTo(tc.in); got != tc.want {
			t.Errorf("ValidateReturnTo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsEmailDomainAllowed(t *testing.T) {
	if !IsEmailDomainAllowed("alice@example.com", nil) {
		t.Errorf("empty allowlist should allow valid email")
	}
	if IsEmailDomainAllowed("not-an-email", nil) {
		t.Errorf("invalid email must be rejected")
	}
	allowed := []string{"@Example.com", "partner.com"}
	if !IsEmailDomainAllowed("Alice@EXAMPLE.COM", allowed) {
		t.Errorf("case-insensitive allowed domain should pass")
	}
	if !IsEmailDomainAllowed("bob@partner.com", allowed) {
		t.Errorf("second allowed domain should pass")
	}
	if IsEmailDomainAllowed("eve@gmail.com", allowed) {
		t.Errorf("disallowed domain must be rejected")
	}
	if IsEmailDomainAllowed("eve@evil-example.com", allowed) {
		t.Errorf("suffix-spoofed domain must be rejected")
	}
}

func rsaPublicToJWK(pub *rsa.PublicKey, kid string) map[string]any {
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	return map[string]any{
		"kty": "RSA",
		"use": "sig",
		"alg": "RS256",
		"kid": kid,
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(eBytes),
	}
}

func ecPublicToJWK(pub *ecdsa.PublicKey, kid string) map[string]any {
	keySize := (pub.Curve.Params().BitSize + 7) / 8
	xBytes := pub.X.Bytes()
	yBytes := pub.Y.Bytes()
	pad := func(b []byte) []byte {
		if len(b) >= keySize {
			return b
		}
		out := make([]byte, keySize)
		copy(out[keySize-len(b):], b)
		return out
	}
	return map[string]any{
		"kty": "EC",
		"use": "sig",
		"alg": "ES256",
		"crv": "P-256",
		"kid": kid,
		"x":   base64.RawURLEncoding.EncodeToString(pad(xBytes)),
		"y":   base64.RawURLEncoding.EncodeToString(pad(yBytes)),
	}
}

func signRS256JWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	payJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign rs256: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func signES256JWT(t *testing.T, priv *ecdsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "ES256", "typ": "JWT", "kid": kid})
	payJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, priv, sum[:])
	if err != nil {
		t.Fatalf("sign es256: %v", err)
	}
	sig := make([]byte, 64)
	rBytes := r.Bytes()
	sBytes := s.Bytes()
	copy(sig[32-len(rBytes):32], rBytes)
	copy(sig[64-len(sBytes):64], sBytes)
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestVerifyIDToken_MockJWKS(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	otherRSA, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("other rsa key: %v", err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ec key: %v", err)
	}

	var mu sync.RWMutex
	jwks := []map[string]any{
		rsaPublicToJWK(&rsaKey.PublicKey, "rsa-1"),
		ecPublicToJWK(&ecKey.PublicKey, "ec-1"),
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 srv.URL,
				"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint":         srv.URL + "/token",
				"jwks_uri":               srv.URL + "/jwks",
			})
		case "/jwks":
			mu.RLock()
			defer mu.RUnlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": jwks})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Now().UTC()
	client := NewOIDCClient(OIDCConfig{
		Issuer:          srv.URL,
		ClientID:        "lensadata-client",
		RedirectURI:     "https://lensadata.local/api/v1/auth/callback",
		GroupsClaim:     "groups",
		HTTPClient:      srv.Client(),
		Now:             func() time.Time { return now },
		JWKSMinInterval: time.Millisecond,
	})
	ctx := context.Background()

	// 1. Valid RS256 token (Keycloak/Google style)
	validClaims := map[string]any{
		"iss":            srv.URL,
		"sub":            "oidc-sub-001",
		"aud":            "lensadata-client",
		"nonce":          "nonce-abc",
		"exp":            now.Add(10 * time.Minute).Unix(),
		"iat":            now.Unix(),
		"email":          "siti@example.com",
		"email_verified": true,
		"name":           "Siti Rahma",
		"groups":         []string{"data-stewards", "mining"},
	}
	got, err := client.VerifyIDToken(ctx, signRS256JWT(t, rsaKey, "rsa-1", validClaims), "nonce-abc")
	if err != nil {
		t.Fatalf("valid RS256 failed: %v", err)
	}
	if got.Subject != "oidc-sub-001" || got.Email != "siti@example.com" || got.Name != "Siti Rahma" || len(got.Groups) != 2 {
		t.Fatalf("unexpected claims: %+v", got)
	}

	// 2. Valid ES256 token + Entra ID style (omitted email_verified, email in preferred_username)
	entraClaims := map[string]any{
		"iss":                srv.URL,
		"sub":                "entra-sub-002",
		"aud":                []string{"lensadata-client"},
		"nonce":              "nonce-ec",
		"exp":                now.Add(10 * time.Minute).Unix(),
		"preferred_username": "budi@example.com",
		"name":               "Budi Santoso",
	}
	gotEC, err := client.VerifyIDToken(ctx, signES256JWT(t, ecKey, "ec-1", entraClaims), "nonce-ec")
	if err != nil {
		t.Fatalf("valid ES256 Entra-style failed: %v", err)
	}
	if gotEC.Email != "budi@example.com" || gotEC.EmailVerified != nil {
		t.Fatalf("unexpected entra claims: %+v", gotEC)
	}

	// 3. Failure cases
	clone := func(overrides map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range validClaims {
			m[k] = v
		}
		for k, v := range overrides {
			m[k] = v
		}
		return m
	}

	badCases := []struct {
		name  string
		token string
		nonce string
	}{
		{"expired", signRS256JWT(t, rsaKey, "rsa-1", clone(map[string]any{"exp": now.Add(-5 * time.Minute).Unix()})), "nonce-abc"},
		{"future nbf", signRS256JWT(t, rsaKey, "rsa-1", clone(map[string]any{"nbf": now.Add(5 * time.Minute).Unix()})), "nonce-abc"},
		{"wrong iss", signRS256JWT(t, rsaKey, "rsa-1", clone(map[string]any{"iss": "https://evil.example"})), "nonce-abc"},
		{"wrong aud", signRS256JWT(t, rsaKey, "rsa-1", clone(map[string]any{"aud": "other-client"})), "nonce-abc"},
		{"wrong nonce", signRS256JWT(t, rsaKey, "rsa-1", validClaims), "different-nonce"},
		{"unverified email", signRS256JWT(t, rsaKey, "rsa-1", clone(map[string]any{"email_verified": false})), "nonce-abc"},
		{"wrong signing key", signRS256JWT(t, otherRSA, "rsa-1", validClaims), "nonce-abc"},
	}
	for _, tc := range badCases {
		if _, err := client.VerifyIDToken(ctx, tc.token, tc.nonce); err == nil {
			t.Errorf("case %q: expected error, got nil", tc.name)
		}
	}

	// Tampered payload
	goodTok := signRS256JWT(t, rsaKey, "rsa-1", validClaims)
	tampered := goodTok[:len(goodTok)-2] + "AA"
	if tampered == goodTok {
		tampered = goodTok[:len(goodTok)-2] + "BB"
	}
	if _, err := client.VerifyIDToken(ctx, tampered, "nonce-abc"); err == nil {
		t.Errorf("tampered signature: expected error, got nil")
	}

	// 4. Key rotation: new kid published to JWKS triggers automatic refresh once interval elapses
	mu.Lock()
	jwks = append(jwks, rsaPublicToJWK(&otherRSA.PublicKey, "rsa-2"))
	mu.Unlock()
	now = now.Add(time.Second)
	if _, err := client.VerifyIDToken(ctx, signRS256JWT(t, otherRSA, "rsa-2", validClaims), "nonce-abc"); err != nil {
		t.Fatalf("key rotation refresh failed: %v", err)
	}
}
