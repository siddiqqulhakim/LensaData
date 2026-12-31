package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultDiscoveryTTL    = 15 * time.Minute
	defaultJWKSMinInterval = 5 * time.Second
	defaultClockSkew       = 60 * time.Second
	maxOIDCResponseBytes   = 1 << 20 // 1 MiB
)

// ErrUnauthorizedTenant is returned when an ID Token's tenant ID (tid) is not
// permitted by AllowedTenants.
var ErrUnauthorizedTenant = errors.New("jwt tenant is not authorized")

// OIDCConfig configures a provider-agnostic OIDC Authorization Code + PKCE client
// compatible with Keycloak, Microsoft Entra ID, Google Identity, Okta, and
// Snowflake-federated corporate IdPs.
type OIDCConfig struct {
	Issuer         string
	ClientID       string
	ClientSecret   string
	RedirectURI    string
	Scopes         string
	EmailClaim     string
	NameClaim      string
	GroupsClaim    string
	AllowedDomains []string
	AllowedTenants []string

	HTTPClient      *http.Client
	Now             func() time.Time
	JWKSMinInterval time.Duration
}

// DiscoveryDoc represents the subset of /.well-known/openid-configuration needed
// for Authorization Code + PKCE + JWKS verification.
type DiscoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint,omitempty"`
}

// TokenResponse represents the IdP token endpoint response.
// Sensitive token values must never be logged.
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	IDToken     string `json:"id_token"`
	ExpiresIn   int    `json:"expires_in"`
}

// IDTokenClaims holds the verified identity attributes extracted from an ID Token.
type IDTokenClaims struct {
	Subject       string
	Email         string
	Name          string
	EmailVerified *bool
	Groups        []string
	TenantID      string
	Issuer        string
	Audience      []string
	Nonce         string
	ExpiresAt     time.Time
	NotBefore     *time.Time
	IssuedAt      *time.Time
}

// OIDCClient manages discovery caching, JWKS caching, PKCE authorization URLs,
// code exchange, and RS*/ES* ID Token verification using the Go standard library.
type OIDCClient struct {
	cfg             OIDCConfig
	httpClient      *http.Client
	now             func() time.Time
	jwksMinInterval time.Duration

	mu               sync.RWMutex
	discovery        *DiscoveryDoc
	discoveryFetched time.Time
	jwksKeys         map[string]crypto.PublicKey // kid -> key
	jwksAll          []crypto.PublicKey          // fallback when kid is absent
	jwksFetched      time.Time
}

// NewOIDCClient creates an OIDC client from cfg.
func NewOIDCClient(cfg OIDCConfig) *OIDCClient {
	if strings.TrimSpace(cfg.Scopes) == "" {
		cfg.Scopes = "openid profile email"
	}
	if strings.TrimSpace(cfg.EmailClaim) == "" {
		cfg.EmailClaim = "email"
	}
	if strings.TrimSpace(cfg.NameClaim) == "" {
		cfg.NameClaim = "name"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	minInt := cfg.JWKSMinInterval
	if minInt <= 0 {
		minInt = defaultJWKSMinInterval
	}
	return &OIDCClient{
		cfg:             cfg,
		httpClient:      hc,
		now:             nowFn,
		jwksMinInterval: minInt,
		jwksKeys:        map[string]crypto.PublicKey{},
	}
}

// GeneratePKCE generates an RFC 7636 S256 code_verifier and code_challenge.
func GeneratePKCE() (verifier string, challenge string, err error) {
	verifier, err = GenerateRandomToken(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// GenerateRandomToken returns nBytes of CSPRNG randomness encoded as base64url (no padding).
func GenerateRandomToken(nBytes int) (string, error) {
	if nBytes < 16 {
		nBytes = 16
	}
	buf := make([]byte, nBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// ValidateReturnTo validates a post-login redirect path to prevent open redirects.
// Only relative paths beginning with a single "/" (no protocol, host, "//", or "\")
// are accepted; invalid values fall back safely to "/".
func ValidateReturnTo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") {
		return "/"
	}
	if strings.HasPrefix(s, "//") || strings.Contains(s, "\\") {
		return "/"
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "/"
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" {
		return "/"
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "/"
	}
	return s
}

// IsEmailDomainAllowed checks whether email's domain is permitted by allowedDomains.
// An empty allowedDomains list permits any syntactically valid email address.
func IsEmailDomainAllowed(email string, allowedDomains []string) bool {
	e := strings.TrimSpace(email)
	at := strings.LastIndex(e, "@")
	if at <= 0 || at >= len(e)-1 {
		return false
	}
	if len(allowedDomains) == 0 {
		return true
	}
	domain := strings.ToLower(strings.TrimSpace(e[at+1:]))
	for _, allowed := range allowedDomains {
		a := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(allowed), "@")))
		if a != "" && domain == a {
			return true
		}
	}
	return false
}

// IsTenantAllowed checks whether a Microsoft Entra ID tenant ID (tid) is permitted
// by allowedTenants. An empty allowedTenants list permits any tenant.
func IsTenantAllowed(tid string, allowedTenants []string) bool {
	if len(allowedTenants) == 0 {
		return true
	}
	t := strings.ToLower(strings.TrimSpace(tid))
	if t == "" {
		return false
	}
	for _, allowed := range allowedTenants {
		a := strings.ToLower(strings.TrimSpace(allowed))
		if a != "" && t == a {
			return true
		}
	}
	return false
}

func isValidTenantID(tid string) bool {
	if tid == "" || len(tid) > 128 {
		return false
	}
	for i := 0; i < len(tid); i++ {
		ch := tid[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-') {
			return false
		}
	}
	return true
}

// Discovery fetches and caches the provider's /.well-known/openid-configuration document.
func (c *OIDCClient) Discovery(ctx context.Context) (*DiscoveryDoc, error) {
	c.mu.RLock()
	if c.discovery != nil && c.now().Sub(c.discoveryFetched) < defaultDiscoveryTTL {
		doc := *c.discovery
		c.mu.RUnlock()
		return &doc, nil
	}
	c.mu.RUnlock()

	wellKnown := strings.TrimRight(c.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wellKnown, nil)
	if err != nil {
		return nil, fmt.Errorf("build discovery request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch discovery document: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discovery endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read discovery document: %w", err)
	}
	var doc DiscoveryDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("decode discovery document: %w", err)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return nil, errors.New("discovery document missing required endpoints")
	}
	if doc.Issuer == "" {
		doc.Issuer = c.cfg.Issuer
	}

	c.mu.Lock()
	c.discovery = &doc
	c.discoveryFetched = c.now()
	c.mu.Unlock()

	copyDoc := doc
	return &copyDoc, nil
}

// AuthorizationURL constructs the IdP authorization URL with PKCE S256, state, and nonce.
func (c *OIDCClient) AuthorizationURL(ctx context.Context, state, nonce, codeChallenge string) (string, error) {
	doc, err := c.Discovery(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", fmt.Errorf("parse authorization_endpoint: %w", err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", c.cfg.RedirectURI)
	q.Set("scope", c.cfg.Scopes)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ExchangeCode exchanges an authorization code + PKCE code_verifier at the IdP token endpoint.
// Uses client_secret_post when ClientSecret is set (universally supported by Keycloak,
// Microsoft Entra ID, Google Identity, and Okta).
func (c *OIDCClient) ExchangeCode(ctx context.Context, code, codeVerifier string) (*TokenResponse, error) {
	if strings.TrimSpace(code) == "" || strings.TrimSpace(codeVerifier) == "" {
		return nil, errors.New("missing authorization code or code_verifier")
	}
	doc, err := c.Discovery(ctx)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.cfg.RedirectURI)
	form.Set("client_id", c.cfg.ClientID)
	form.Set("code_verifier", codeVerifier)
	if c.cfg.ClientSecret != "" {
		form.Set("client_secret", c.cfg.ClientSecret)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token exchange request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token endpoint returned HTTP %d", resp.StatusCode)
	}
	var tok TokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return nil, fmt.Errorf("decode token response: %w", err)
	}
	if strings.TrimSpace(tok.IDToken) == "" {
		return nil, errors.New("token response missing id_token")
	}
	return &tok, nil
}

// VerifyIDToken validates a compact JWS ID Token against the provider's JWKS and checks
// signature (RS256/384/512, ES256/384/512), iss, aud, exp, nbf, nonce, and email_verified.
func (c *OIDCClient) VerifyIDToken(ctx context.Context, rawToken, expectedNonce string) (*IDTokenClaims, error) {
	parts := strings.Split(strings.TrimSpace(rawToken), ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed jwt")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("invalid jwt header encoding")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("invalid jwt payload encoding")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("invalid jwt signature encoding")
	}

	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return nil, errors.New("invalid jwt header json")
	}
	if !isSupportedJWSAlg(hdr.Alg) {
		return nil, fmt.Errorf("unsupported jwt alg: %q", hdr.Alg)
	}

	doc, err := c.Discovery(ctx)
	if err != nil {
		return nil, err
	}

	keys, err := c.resolveVerifyKeys(ctx, doc.JWKSURI, hdr.Kid)
	if err != nil {
		return nil, err
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	verified := false
	for _, pub := range keys {
		if verifyJWSSignature(hdr.Alg, pub, signingInput, sigBytes) == nil {
			verified = true
			break
		}
	}
	if !verified {
		return nil, errors.New("invalid jwt signature")
	}

	var rawClaims map[string]any
	if err := json.Unmarshal(payloadBytes, &rawClaims); err != nil {
		return nil, errors.New("invalid jwt claims json")
	}

	iss := claimString(rawClaims, "iss")
	tid := strings.TrimSpace(claimString(rawClaims, "tid"))
	if strings.Contains(doc.Issuer, "{tenantid}") {
		// Multi-tenant Microsoft Entra ID v2.0 discovery returns a template issuer:
		// https://login.microsoftonline.com/{tenantid}/v2.0.
		if len(c.cfg.AllowedTenants) == 0 && len(c.cfg.AllowedDomains) == 0 {
			return nil, errors.New("multi-tenant oidc requires allowed_tenants or allowed_domains")
		}
		if !isValidTenantID(tid) {
			return nil, errors.New("jwt missing or invalid tid claim for multi-tenant issuer")
		}
		expectedIss := strings.ReplaceAll(doc.Issuer, "{tenantid}", tid)
		if iss == "" || iss != expectedIss {
			return nil, fmt.Errorf("jwt issuer mismatch: %q", iss)
		}
	} else {
		if iss == "" || (iss != doc.Issuer && iss != c.cfg.Issuer) {
			return nil, fmt.Errorf("jwt issuer mismatch: %q", iss)
		}
	}
	if !IsTenantAllowed(tid, c.cfg.AllowedTenants) {
		return nil, fmt.Errorf("%w: %q", ErrUnauthorizedTenant, tid)
	}

	auds := claimStringSlice(rawClaims, "aud")
	if !containsString(auds, c.cfg.ClientID) {
		return nil, errors.New("jwt audience mismatch")
	}
	if len(auds) > 1 {
		if azp := claimString(rawClaims, "azp"); azp != "" && azp != c.cfg.ClientID {
			return nil, errors.New("jwt azp mismatch")
		}
	}

	now := c.now()
	expUnix, ok := claimInt64(rawClaims, "exp")
	if !ok {
		return nil, errors.New("jwt missing exp claim")
	}
	expTime := time.Unix(expUnix, 0).UTC()
	if now.After(expTime.Add(defaultClockSkew)) {
		return nil, errors.New("jwt expired")
	}

	var nbfTime *time.Time
	if nbfUnix, ok := claimInt64(rawClaims, "nbf"); ok {
		t := time.Unix(nbfUnix, 0).UTC()
		if now.Add(defaultClockSkew).Before(t) {
			return nil, errors.New("jwt not yet valid")
		}
		nbfTime = &t
	}
	var iatTime *time.Time
	if iatUnix, ok := claimInt64(rawClaims, "iat"); ok {
		t := time.Unix(iatUnix, 0).UTC()
		iatTime = &t
	}

	nonce := claimString(rawClaims, "nonce")
	if expectedNonce != "" {
		if subtle.ConstantTimeCompare([]byte(nonce), []byte(expectedNonce)) != 1 {
			return nil, errors.New("jwt nonce mismatch")
		}
	}

	sub := claimString(rawClaims, "sub")
	if sub == "" {
		return nil, errors.New("jwt missing sub claim")
	}

	// Only reject email_verified when explicitly present and false (Microsoft Entra ID
	// v2.0 tokens frequently omit email_verified, whereas Google and Keycloak send true).
	var emailVerified *bool
	if v, exists := rawClaims["email_verified"]; exists {
		if b, ok := v.(bool); ok {
			emailVerified = &b
			if !b {
				return nil, errors.New("jwt email is not verified")
			}
		}
	}

	email := strings.TrimSpace(claimString(rawClaims, c.cfg.EmailClaim))
	if email == "" && c.cfg.EmailClaim == "email" {
		// Entra ID fallback: corporate/guest accounts may supply email in preferred_username or upn.
		for _, alt := range []string{"preferred_username", "upn"} {
			if cand := strings.TrimSpace(claimString(rawClaims, alt)); strings.Contains(cand, "@") {
				email = cand
				break
			}
		}
	}
	if email == "" {
		return nil, errors.New("jwt missing email claim")
	}

	name := strings.TrimSpace(claimString(rawClaims, c.cfg.NameClaim))
	if name == "" {
		name = strings.TrimSpace(claimString(rawClaims, "preferred_username"))
	}
	if name == "" {
		name = email
	}

	var groups []string
	if c.cfg.GroupsClaim != "" {
		groups = claimStringSlice(rawClaims, c.cfg.GroupsClaim)
	}
	if groups == nil {
		groups = []string{}
	}

	return &IDTokenClaims{
		Subject:       sub,
		Email:         email,
		Name:          name,
		EmailVerified: emailVerified,
		Groups:        groups,
		TenantID:      tid,
		Issuer:        iss,
		Audience:      auds,
		Nonce:         nonce,
		ExpiresAt:     expTime,
		NotBefore:     nbfTime,
		IssuedAt:      iatTime,
	}, nil
}

func (c *OIDCClient) resolveVerifyKeys(ctx context.Context, jwksURI, kid string) ([]crypto.PublicKey, error) {
	if keys := c.lookupCachedKeys(kid); len(keys) > 0 {
		return keys, nil
	}
	if err := c.refreshJWKS(ctx, jwksURI); err != nil {
		return nil, err
	}
	keys := c.lookupCachedKeys(kid)
	if len(keys) == 0 {
		return nil, fmt.Errorf("no matching jwk found for kid %q", kid)
	}
	return keys, nil
}

func (c *OIDCClient) lookupCachedKeys(kid string) []crypto.PublicKey {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if kid != "" {
		if k, ok := c.jwksKeys[kid]; ok {
			return []crypto.PublicKey{k}
		}
		return nil
	}
	if len(c.jwksAll) > 0 {
		out := make([]crypto.PublicKey, len(c.jwksAll))
		copy(out, c.jwksAll)
		return out
	}
	return nil
}

func (c *OIDCClient) refreshJWKS(ctx context.Context, jwksURI string) error {
	c.mu.Lock()
	if !c.jwksFetched.IsZero() && c.now().Sub(c.jwksFetched) < c.jwksMinInterval {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return fmt.Errorf("build jwks request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch jwks: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jwks endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCResponseBytes))
	if err != nil {
		return fmt.Errorf("read jwks: %w", err)
	}

	var doc struct {
		Keys []jwkKey `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("decode jwks: %w", err)
	}

	byKid := map[string]crypto.PublicKey{}
	all := make([]crypto.PublicKey, 0, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pub, err := k.toPublicKey()
		if err != nil {
			continue
		}
		all = append(all, pub)
		if k.Kid != "" {
			byKid[k.Kid] = pub
		}
	}

	c.mu.Lock()
	c.jwksKeys = byKid
	c.jwksAll = all
	c.jwksFetched = c.now()
	c.mu.Unlock()
	return nil
}

type jwkKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	// RSA
	N string `json:"n"`
	E string `json:"e"`
	// EC
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (k jwkKey) toPublicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nb) == 0 {
			return nil, errors.New("invalid rsa n")
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eb) == 0 {
			return nil, errors.New("invalid rsa e")
		}
		e := 0
		for _, b := range eb {
			e = e<<8 | int(b)
		}
		if e < 3 {
			return nil, errors.New("invalid rsa exponent")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}, nil
	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("unsupported ec curve: %q", k.Crv)
		}
		xb, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xb) == 0 {
			return nil, errors.New("invalid ec x")
		}
		yb, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil || len(yb) == 0 {
			return nil, errors.New("invalid ec y")
		}
		x := new(big.Int).SetBytes(xb)
		y := new(big.Int).SetBytes(yb)
		if !curve.IsOnCurve(x, y) {
			return nil, errors.New("ec point not on curve")
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil
	default:
		return nil, fmt.Errorf("unsupported jwk kty: %q", k.Kty)
	}
}

func isSupportedJWSAlg(alg string) bool {
	switch alg {
	case "RS256", "RS384", "RS512", "ES256", "ES384", "ES512":
		return true
	default:
		return false
	}
}

func verifyJWSSignature(alg string, pub crypto.PublicKey, signingInput, sig []byte) error {
	var h crypto.Hash
	var newHash func() hash.Hash
	switch alg {
	case "RS256", "ES256":
		h = crypto.SHA256
		newHash = sha256.New
	case "RS384", "ES384":
		h = crypto.SHA384
		newHash = sha512.New384
	case "RS512", "ES512":
		h = crypto.SHA512
		newHash = sha512.New
	default:
		return fmt.Errorf("unsupported alg: %s", alg)
	}

	hasher := newHash()
	hasher.Write(signingInput)
	digest := hasher.Sum(nil)

	switch alg[0:2] {
	case "RS":
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return errors.New("key type mismatch for RS*")
		}
		return rsa.VerifyPKCS1v15(rsaPub, h, digest, sig)
	case "ES":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return errors.New("key type mismatch for ES*")
		}
		keySize := (ecPub.Curve.Params().BitSize + 7) / 8
		if len(sig) != 2*keySize {
			return errors.New("invalid ecdsa signature length")
		}
		r := new(big.Int).SetBytes(sig[:keySize])
		s := new(big.Int).SetBytes(sig[keySize:])
		if !ecdsa.Verify(ecPub, digest, r, s) {
			return errors.New("ecdsa signature verification failed")
		}
		return nil
	default:
		return errors.New("unsupported alg family")
	}
}

func claimString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func claimInt64(m map[string]any, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	f, ok := v.(float64)
	if !ok {
		return 0, false
	}
	return int64(f), true
}

func claimStringSlice(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, elem := range t {
			if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
