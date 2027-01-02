package jobs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"lensadata/backend/internal/secrets"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mustEncryptB64(t *testing.T, key []byte, payload map[string]string) string {
	t.Helper()
	blob, err := secrets.Encrypt(key, payload)
	if err != nil {
		t.Fatalf("encrypt test payload: %v", err)
	}
	return base64.StdEncoding.EncodeToString(blob)
}

func TestDecryptJobSecrets(t *testing.T) {
	primary := secrets.DeriveKey("dedicated-secrets-encryption-key-0123456789")
	fallback := secrets.DeriveKey("legacy-session-secret-key-0123456789abcdef")
	wrong := secrets.DeriveKey("completely-different-unknown-key-0123456789")

	t.Run("empty input returns nil without error", func(t *testing.T) {
		creds, err := decryptJobSecrets("   ", primary, fallback)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if creds != nil {
			t.Fatalf("expected nil creds, got %v", creds)
		}
	})

	t.Run("primary key decrypts successfully", func(t *testing.T) {
		enc := mustEncryptB64(t, primary, map[string]string{"password": "pw-primary"})
		creds, err := decryptJobSecrets(enc, primary, fallback)
		if err != nil {
			t.Fatalf("decrypt with primary key failed: %v", err)
		}
		if creds["password"] != "pw-primary" {
			t.Fatalf("password = %q, want %q", creds["password"], "pw-primary")
		}
	})

	t.Run("fallback key decrypts credentials encrypted with legacy SESSION_SECRET", func(t *testing.T) {
		enc := mustEncryptB64(t, fallback, map[string]string{"client_secret": "pbi-secret-legacy"})
		creds, err := decryptJobSecrets(enc, primary, fallback)
		if err != nil {
			t.Fatalf("decrypt with fallback key failed: %v", err)
		}
		if creds["client_secret"] != "pbi-secret-legacy" {
			t.Fatalf("client_secret = %q, want %q", creds["client_secret"], "pbi-secret-legacy")
		}
	})

	t.Run("invalid base64 fails explicitly", func(t *testing.T) {
		if _, err := decryptJobSecrets("!!!not-valid-base64!!!", primary, fallback); err == nil {
			t.Fatal("expected base64 decode error, got nil")
		}
	})

	t.Run("wrong key fails explicitly with primary and fallback configured", func(t *testing.T) {
		enc := mustEncryptB64(t, wrong, map[string]string{"password": "unreachable"})
		if _, err := decryptJobSecrets(enc, primary, fallback); err == nil {
			t.Fatal("expected decryption error with wrong key, got nil")
		}
	})

	t.Run("no keys configured fails explicitly when secrets_enc is non-empty", func(t *testing.T) {
		enc := mustEncryptB64(t, primary, map[string]string{"password": "pw"})
		if _, err := decryptJobSecrets(enc, nil, nil); err == nil {
			t.Fatal("expected error when no encryption key is configured, got nil")
		}
	})
}

func TestSnowflakeIngestWorker_SecretsDecryptFailureDoesNotCallWorker(t *testing.T) {
	primary := secrets.DeriveKey("dedicated-secrets-encryption-key-0123456789")
	fallback := secrets.DeriveKey("legacy-session-secret-key-0123456789abcdef")
	wrong := secrets.DeriveKey("unknown-key-cannot-decrypt-0123456789abcdef")

	var calls atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{
				StatusCode: http.StatusAccepted,
				Body:       io.NopCloser(bytes.NewBufferString(`{"ok":true}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	worker := &SnowflakeIngestWorker{
		WorkerURL:          "http://ingestion-worker.test",
		Token:              "test-token",
		SecretsKey:         primary,
		FallbackSecretsKey: fallback,
		HTTPClient:         client,
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	job := &river.Job[SnowflakeIngestArgs]{
		JobRow: &rivertype.JobRow{ID: 1},
		Args: SnowflakeIngestArgs{
			RunID:       "sf-test-fail",
			ServiceName: "sf_prod",
			Config:      map[string]any{"account": "acct", "username": "user"},
			SecretsEnc:  mustEncryptB64(t, wrong, map[string]string{"password": "secret"}),
		},
	}

	err := worker.Work(context.Background(), job)
	if err == nil {
		t.Fatal("expected job failure when credentials cannot be decrypted, got nil")
	}
	if !strings.Contains(err.Error(), "decrypt") {
		t.Fatalf("expected error message to mention decryption failure, got %q", err.Error())
	}
	if calls.Load() != 0 {
		t.Fatalf("worker HTTP endpoint was called %d times on decrypt failure, want 0", calls.Load())
	}
}

func TestSnowflakeIngestWorker_SecretsFallbackKeyForwardsCredentials(t *testing.T) {
	primary := secrets.DeriveKey("dedicated-secrets-encryption-key-0123456789")
	fallback := secrets.DeriveKey("legacy-session-secret-key-0123456789abcdef")

	var gotPassword string
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body struct {
				ConnectionConfig map[string]any `json:"connection_config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotPassword, _ = body.ConnectionConfig["password"].(string)
			// Return 400 to end Work() immediately without waiting on poll sleeps.
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       io.NopCloser(bytes.NewBufferString(`{"error":"stop"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	worker := &SnowflakeIngestWorker{
		WorkerURL:          "http://ingestion-worker.test",
		Token:              "test-token",
		SecretsKey:         primary,
		FallbackSecretsKey: fallback,
		HTTPClient:         client,
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	job := &river.Job[SnowflakeIngestArgs]{
		JobRow: &rivertype.JobRow{ID: 2},
		Args: SnowflakeIngestArgs{
			RunID:       "sf-test-fallback",
			ServiceName: "sf_prod",
			Config:      map[string]any{"account": "acct", "username": "user"},
			SecretsEnc:  mustEncryptB64(t, fallback, map[string]string{"password": "fallback-sf-password"}),
		},
	}

	_ = worker.Work(context.Background(), job)
	if gotPassword != "fallback-sf-password" {
		t.Fatalf("forwarded password = %q, want %q", gotPassword, "fallback-sf-password")
	}
}

func TestPowerbiIngestWorker_SecretsDecryptFailureAndFallback(t *testing.T) {
	primary := secrets.DeriveKey("dedicated-secrets-encryption-key-0123456789")
	fallback := secrets.DeriveKey("legacy-session-secret-key-0123456789abcdef")
	wrong := secrets.DeriveKey("unknown-key-cannot-decrypt-0123456789abcdef")

	t.Run("decrypt failure aborts before calling worker", func(t *testing.T) {
		var calls atomic.Int32
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				return &http.Response{
					StatusCode: http.StatusAccepted,
					Body:       io.NopCloser(bytes.NewBufferString(`{"ok":true}`)),
					Header:     make(http.Header),
				}, nil
			}),
		}

		worker := &PowerbiIngestWorker{
			WorkerURL:          "http://ingestion-worker.test",
			Token:              "test-token",
			SecretsKey:         primary,
			FallbackSecretsKey: fallback,
			HTTPClient:         client,
			Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		job := &river.Job[PowerbiIngestArgs]{
			JobRow: &rivertype.JobRow{ID: 3},
			Args: PowerbiIngestArgs{
				RunID:       "pbi-test-fail",
				ServiceName: "pbi_prod",
				Config:      map[string]any{"tenant_id": "t", "client_id": "c"},
				SecretsEnc:  mustEncryptB64(t, wrong, map[string]string{"client_secret": "s"}),
			},
		}

		err := worker.Work(context.Background(), job)
		if err == nil {
			t.Fatal("expected job failure on decrypt error, got nil")
		}
		if !strings.Contains(err.Error(), "decrypt") {
			t.Fatalf("expected error message to mention decryption failure, got %q", err.Error())
		}
		if calls.Load() != 0 {
			t.Fatalf("worker HTTP endpoint was called %d times on decrypt failure, want 0", calls.Load())
		}
	})

	t.Run("fallback key decrypts and forwards client_secret", func(t *testing.T) {
		var gotSecret string
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var body struct {
					ConnectionConfig map[string]any `json:"connection_config"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				gotSecret, _ = body.ConnectionConfig["client_secret"].(string)
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":"stop"}`)),
					Header:     make(http.Header),
				}, nil
			}),
		}

		worker := &PowerbiIngestWorker{
			WorkerURL:          "http://ingestion-worker.test",
			Token:              "test-token",
			SecretsKey:         primary,
			FallbackSecretsKey: fallback,
			HTTPClient:         client,
			Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		job := &river.Job[PowerbiIngestArgs]{
			JobRow: &rivertype.JobRow{ID: 4},
			Args: PowerbiIngestArgs{
				RunID:       "pbi-test-fallback",
				ServiceName: "pbi_prod",
				Config:      map[string]any{"tenant_id": "t", "client_id": "c"},
				SecretsEnc:  mustEncryptB64(t, fallback, map[string]string{"client_secret": "fallback-pbi-secret"}),
			},
		}

		_ = worker.Work(context.Background(), job)
		if gotSecret != "fallback-pbi-secret" {
			t.Fatalf("forwarded client_secret = %q, want %q", gotSecret, "fallback-pbi-secret")
		}
	})
}
