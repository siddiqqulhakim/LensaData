// Package secrets encrypts small service credential payloads at rest using
// AES-256-GCM. The key is derived from SESSION_SECRET so the API and the job
// worker (which both receive it) can decrypt without extra configuration.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
)

const keyContext = "lensadata:service-secrets:v1:"

// DeriveKey builds a 32-byte AES key from the session secret.
func DeriveKey(sessionSecret string) []byte {
	sum := sha256.Sum256([]byte(keyContext + sessionSecret))
	return sum[:]
}

// Encrypt marshals payload to JSON and returns nonce||ciphertext.
// Returns nil for an empty payload.
func Encrypt(key []byte, payload map[string]string) ([]byte, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

// Decrypt reverses Encrypt. A nil/empty blob yields an empty map.
func Decrypt(key, blob []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(blob) == 0 {
		return out, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(blob) < gcm.NonceSize() {
		return nil, errors.New("secrets blob too short")
	}
	nonce, ciphertext := blob[:gcm.NonceSize()], blob[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}
