package secrets

import "testing"

func TestEncryptDecryptRoundTrip(t *testing.T) {
	key := DeriveKey("test-secret")
	in := map[string]string{"password": "s3cret", "passphrase": "p@ss"}
	blob, err := Encrypt(key, in)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if len(blob) == 0 {
		t.Fatal("expected non-empty ciphertext")
	}
	// Ciphertext must not contain the plaintext.
	if string(blob) == "" || containsSub(string(blob), "s3cret") {
		t.Fatalf("plaintext leaked into ciphertext")
	}
	out, err := Decrypt(key, blob)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if out["password"] != "s3cret" || out["passphrase"] != "p@ss" {
		t.Fatalf("round trip mismatch: %v", out)
	}
}

func TestDecryptWrongKeyFails(t *testing.T) {
	blob, err := Encrypt(DeriveKey("a"), map[string]string{"password": "x"})
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if _, err := Decrypt(DeriveKey("b"), blob); err == nil {
		t.Fatal("expected decrypt failure with wrong key")
	}
}

func TestEncryptEmptyAndDecryptEmpty(t *testing.T) {
	blob, err := Encrypt(DeriveKey("k"), map[string]string{})
	if err != nil || blob != nil {
		t.Fatalf("empty encrypt = %v, %v; want nil, nil", blob, err)
	}
	out, err := Decrypt(DeriveKey("k"), nil)
	if err != nil || len(out) != 0 {
		t.Fatalf("empty decrypt = %v, %v; want empty map", out, err)
	}
}

func containsSub(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
