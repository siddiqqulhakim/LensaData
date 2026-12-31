package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const CookieName = "lensadata_session"

// Session is the payload encoded in the signed cookie:
// "<user_id>.<issued_at_unix>.<jti>.<signature>" (legacy 3-part format also accepted).
type Session struct {
	UserID    uuid.UUID
	IssuedAt  time.Time
	ExpiresAt time.Time
	Signature string
}

// Signer signs, verifies, and revokes session cookies with HMAC-SHA256.
type Signer struct {
	secret []byte
	ttl    time.Duration

	revokedMu sync.RWMutex
	revoked   map[string]time.Time // sha256(sig) -> expiresAt
}

func NewSigner(secret string, ttl time.Duration) *Signer {
	return &Signer{
		secret:  []byte(secret),
		ttl:     ttl,
		revoked: map[string]time.Time{},
	}
}

// Issue creates a signed session token for userID with a random per-session ID.
func (s *Signer) Issue(userID uuid.UUID) (string, Session, error) {
	now := time.Now().UTC()
	var jtiBuf [12]byte
	if _, err := io.ReadFull(rand.Reader, jtiBuf[:]); err != nil {
		return "", Session{}, fmt.Errorf("generate session jti: %w", err)
	}
	payload := fmt.Sprintf("%s.%d.%s", userID.String(), now.Unix(), hex.EncodeToString(jtiBuf[:]))
	sig := s.sign(payload)
	token := payload + "." + sig
	return token, Session{UserID: userID, IssuedAt: now, ExpiresAt: now.Add(s.ttl), Signature: sig}, nil
}

// Revoke invalidates a specific session token until its natural expiration.
func (s *Signer) Revoke(token string) {
	sess, err := s.verifyUnrevoked(token)
	if err != nil {
		return
	}
	key := revocationKey(sess.Signature)
	now := time.Now().UTC()
	s.revokedMu.Lock()
	defer s.revokedMu.Unlock()
	if s.revoked == nil {
		s.revoked = map[string]time.Time{}
	}
	for k, exp := range s.revoked {
		if now.After(exp) {
			delete(s.revoked, k)
		}
	}
	s.revoked[key] = sess.ExpiresAt
}

// IsRevoked reports whether a session signature has been revoked.
func (s *Signer) IsRevoked(sig string) bool {
	key := revocationKey(sig)
	s.revokedMu.RLock()
	exp, ok := s.revoked[key]
	s.revokedMu.RUnlock()
	if !ok {
		return false
	}
	return time.Now().UTC().Before(exp) || time.Now().UTC().Equal(exp)
}

// Verify checks the signature, expiry, and revocation status, returning the Session on success.
func (s *Signer) Verify(token string) (Session, error) {
	sess, err := s.verifyUnrevoked(token)
	if err != nil {
		return Session{}, err
	}
	if s.IsRevoked(sess.Signature) {
		return Session{}, errors.New("session revoked")
	}
	return sess, nil
}

func (s *Signer) verifyUnrevoked(token string) (Session, error) {
	parts := strings.Split(token, ".")
	var payload, sig string
	switch len(parts) {
	case 3:
		payload = parts[0] + "." + parts[1]
		sig = parts[2]
	case 4:
		payload = parts[0] + "." + parts[1] + "." + parts[2]
		sig = parts[3]
	default:
		return Session{}, errors.New("malformed session token")
	}
	expected := s.sign(payload)
	if !hmac.Equal([]byte(expected), []byte(sig)) {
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
	return Session{UserID: uid, IssuedAt: issued, ExpiresAt: expires, Signature: sig}, nil
}

func (s *Signer) sign(payload string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func revocationKey(sig string) string {
	sum := sha256.Sum256([]byte(sig))
	return hex.EncodeToString(sum[:])
}
