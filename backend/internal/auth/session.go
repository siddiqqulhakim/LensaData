package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const CookieName = "lensadata_session"

// Session is the payload encoded in the signed cookie:
// "<user_id>.<issued_at_unix>.<signature>"
type Session struct {
	UserID    uuid.UUID
	IssuedAt  time.Time
	ExpiresAt time.Time
	Signature string
}

// Signer signs and verifies session cookies with HMAC-SHA256.
type Signer struct {
	secret []byte
	ttl    time.Duration
}

func NewSigner(secret string, ttl time.Duration) *Signer {
	return &Signer{secret: []byte(secret), ttl: ttl}
}

// Issue creates a signed session token for userID.
func (s *Signer) Issue(userID uuid.UUID) (string, Session, error) {
	now := time.Now().UTC()
	payload := fmt.Sprintf("%s.%d", userID.String(), now.Unix())
	sig := s.sign(payload)
	token := payload + "." + sig
	return token, Session{UserID: userID, IssuedAt: now, ExpiresAt: now.Add(s.ttl), Signature: sig}, nil
}

// Verify checks the signature and expiry, returning the Session on success.
func (s *Signer) Verify(token string) (Session, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Session{}, errors.New("malformed session token")
	}
	payload := parts[0] + "." + parts[1]
	expected := s.sign(payload)
	if !hmac.Equal([]byte(expected), []byte(parts[2])) {
		return Session{}, errors.New("invalid session signature")
	}
	uid, err := uuid.Parse(parts[0])
	if err != nil {
		return Session{}, errors.New("invalid user id in session")
	}
	issuedUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return Session{}, errors.New("invalid issue time in session")
	}
	issued := time.Unix(issuedUnix, 0).UTC()
	expires := issued.Add(s.ttl)
	if time.Now().UTC().After(expires) {
		return Session{}, errors.New("session expired")
	}
	return Session{UserID: uid, IssuedAt: issued, ExpiresAt: expires, Signature: parts[2]}, nil
}

func (s *Signer) sign(payload string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// RandomToken returns a URL-safe random token (used for test/dev helpers).
func RandomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
