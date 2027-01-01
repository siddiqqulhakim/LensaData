package auth

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSignerIssueVerify(t *testing.T) {
	s := NewSigner("0123456789abcdef0123456789abcdef", 24*time.Hour)
	uid := uuid.New()
	token, _, err := s.Issue(uid)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	sess, err := s.Verify(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if sess.UserID != uid {
		t.Fatalf("user id mismatch: %s != %s", sess.UserID, uid)
	}
}

func TestSignerRejectsTamperedToken(t *testing.T) {
	s := NewSigner("0123456789abcdef0123456789abcdef", 24*time.Hour)
	uid := uuid.New()
	token, _, _ := s.Issue(uid)
	last := token[len(token)-1]
	flipped := "0"
	if last == '0' {
		flipped = "1"
	}
	bad := token[:len(token)-1] + flipped
	if _, err := s.Verify(bad); err == nil {
		t.Fatal("expected tampered token to be rejected")
	}
}

func TestSignerRejectsExpired(t *testing.T) {
	s := NewSigner("0123456789abcdef0123456789abcdef", -time.Second)
	uid := uuid.New()
	token, _, _ := s.Issue(uid)
	if _, err := s.Verify(token); err == nil {
		t.Fatal("expected expired token to be rejected")
	}
}

func TestSignerRejectsWrongSecret(t *testing.T) {
	a := NewSigner("0123456789abcdef0123456789abcdef", 24*time.Hour)
	b := NewSigner("ffffffffffffffffffffffffffffffff", 24*time.Hour)
	token, _, _ := a.Issue(uuid.New())
	if _, err := b.Verify(token); err == nil {
		t.Fatal("expected token signed with other secret to be rejected")
	}
}

func TestSignerRevokeInvalidatesOnlyRevokedSession(t *testing.T) {
	s := NewSigner("0123456789abcdef0123456789abcdef", 24*time.Hour)
	uid := uuid.New()
	tok1, _, err := s.Issue(uid)
	if err != nil {
		t.Fatalf("issue 1: %v", err)
	}
	tok2, _, err := s.Issue(uid)
	if err != nil {
		t.Fatalf("issue 2: %v", err)
	}
	s.Revoke(tok1)
	if _, err := s.Verify(tok1); err == nil {
		t.Fatal("expected revoked session token to be rejected")
	}
	if _, err := s.Verify(tok2); err != nil {
		t.Fatalf("expected non-revoked session token to remain valid: %v", err)
	}
}
