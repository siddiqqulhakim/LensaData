package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
)

func TestFilterChangedCandidates_SkipsUnchangedHash(t *testing.T) {
	text := BuildAssetEmbedText("fct_orders", "sf.db.mart.fct_orders", "table", "Finance", "Daily orders", []string{"order_id", "gross_rev"}, []string{"gold"})
	hash := HashCanonicalText(text)

	unchanged := embedCandidate{
		ID:           uuid.New(),
		Canonical:    text,
		TextHash:     hash,
		ExistingHash: hash,
		HasEmbedding: true,
	}
	missingVector := embedCandidate{
		ID:           uuid.New(),
		Canonical:    text,
		TextHash:     hash,
		ExistingHash: hash,
		HasEmbedding: false,
	}
	changedText := embedCandidate{
		ID:           uuid.New(),
		Canonical:    text + " updated",
		TextHash:     HashCanonicalText(text + " updated"),
		ExistingHash: hash,
		HasEmbedding: true,
	}
	empty := embedCandidate{
		ID:        uuid.New(),
		Canonical: "   ",
		TextHash:  HashCanonicalText(""),
	}

	got := FilterChangedCandidates([]embedCandidate{unchanged, missingVector, changedText, empty})
	if len(got) != 2 {
		t.Fatalf("expected 2 candidates needing embedding, got %d", len(got))
	}
	if got[0].ID != missingVector.ID || got[1].ID != changedText.ID {
		t.Fatalf("unexpected filtered candidates: %+v", got)
	}
}

func TestFormatVectorLiteral(t *testing.T) {
	got := FormatVectorLiteral([]float32{0.5, -0.25, 0})
	if got != "[0.5,-0.25,0]" {
		t.Fatalf("unexpected vector literal: %s", got)
	}
}

func TestCanonicalTextBuilders(t *testing.T) {
	col := BuildColumnEmbedText("msisdn_no", "VARCHAR", "Customer mobile phone number", "dim_customer")
	if !strings.Contains(col, "msisdn_no") || !strings.Contains(col, "dim_customer") {
		t.Fatalf("unexpected column text: %s", col)
	}
	term := BuildGlossaryEmbedText("Gross Revenue", "Total sales before deductions", []string{"Pendapatan Kotor"}, "Finance")
	if !strings.Contains(term, "Pendapatan Kotor") || !strings.Contains(term, "Finance") {
		t.Fatalf("unexpected glossary text: %s", term)
	}
	tag := BuildTagEmbedText("PII", "Phone Number", "Personal phone number")
	if !strings.Contains(tag, "PII") || !strings.Contains(tag, "Phone Number") {
		t.Fatalf("unexpected tag text: %s", tag)
	}
}

func TestEmbedSyncWorker_DisabledNoOp(t *testing.T) {
	w := &EmbedSyncWorker{Enabled: false}
	if err := w.Work(context.Background(), &river.Job[EmbedSyncArgs]{Args: EmbedSyncArgs{EntityType: EmbedEntityAll}}); err != nil {
		t.Fatalf("expected nil when disabled, got %v", err)
	}
}

func TestCallEmbedAPI_AuthAndUnavailable(t *testing.T) {
	var seenAuth string
	var seenMode string
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seenAuth = req.Header.Get("Authorization")
		var payload map[string]any
		_ = json.NewDecoder(req.Body).Decode(&payload)
		seenMode, _ = payload["mode"].(string)
		if strings.HasSuffix(req.URL.Host, "503") {
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader(`{"error":"embedding_unavailable"}`)),
				Header:     make(http.Header),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"model":"intfloat/multilingual-e5-small","dim":3,"vectors":[[0.6,0.8,0.0]]}`)),
			Header:     make(http.Header),
		}, nil
	})

	w := &EmbedSyncWorker{
		WorkerURL:  "http://worker.local",
		Token:      "secret-tok",
		HTTPClient: &http.Client{Transport: rt},
	}
	vecs, err := w.callEmbedAPI(context.Background(), []string{"hello"}, "passage")
	if err != nil {
		t.Fatalf("callEmbedAPI failed: %v", err)
	}
	if seenAuth != "Bearer secret-tok" || seenMode != "passage" {
		t.Fatalf("unexpected auth/mode: %q / %q", seenAuth, seenMode)
	}
	if len(vecs) != 1 || len(vecs[0]) != 3 {
		t.Fatalf("unexpected vectors: %+v", vecs)
	}

	w.WorkerURL = "http://worker503"
	_, err = w.callEmbedAPI(context.Background(), []string{"hello"}, "passage")
	if !errors.Is(err, errEmbeddingUnavailable) {
		t.Fatalf("expected errEmbeddingUnavailable on 503, got %v", err)
	}
}
