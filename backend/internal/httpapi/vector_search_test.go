package httpapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"lensadata/backend/internal/config"
)

type stubRoundTripper func(req *http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestFuseRRF_RanksHybridMatchHighest(t *testing.T) {
	bm25 := map[string]int{
		"asset-lexical-only": 1,
		"asset-both":         2,
		"asset-low":          10,
	}
	vector := map[string]int{
		"asset-semantic-only": 1,
		"asset-both":          2,
	}

	res := FuseRRF(bm25, vector, 60)
	if len(res) != 4 {
		t.Fatalf("expected 4 results, got %d", len(res))
	}
	// asset-both appears in both rankings (2 * 0.5 / 62) > single rank-1 (0.5 / 61).
	if res[0].ID != "asset-both" {
		t.Fatalf("expected asset-both first, got %s (%+v)", res[0].ID, res)
	}
	// Tie between asset-lexical-only and asset-semantic-only resolves deterministically by ID.
	if res[1].ID != "asset-lexical-only" || res[2].ID != "asset-semantic-only" {
		t.Fatalf("unexpected tie-breaking order: %+v", res)
	}
	if res[3].ID != "asset-low" {
		t.Fatalf("expected asset-low last, got %s", res[3].ID)
	}
}

func TestQueryEmbedCache_LRUAndTTL(t *testing.T) {
	now := time.Now()
	c := newQueryEmbedCache(2, 5*time.Minute)
	c.nowFn = func() time.Time { return now }

	c.Set("Gross Revenue", []float32{1, 0})
	c.Set("Customer Phone", []float32{0, 1})

	// Access "gross revenue" (case/whitespace normalized) so it becomes MRU.
	got, ok := c.Get("  gross   revenue ")
	if !ok || len(got) != 2 || got[0] != 1 {
		t.Fatalf("expected cache hit for normalized query, got %v %v", got, ok)
	}

	// Inserting a 3rd entry evicts "Customer Phone" (LRU).
	c.Set("Branch Sales", []float32{0.5, 0.5})
	if _, ok := c.Get("Customer Phone"); ok {
		t.Fatalf("expected Customer Phone to be evicted")
	}
	if _, ok := c.Get("gross revenue"); !ok {
		t.Fatalf("expected gross revenue to remain cached")
	}

	// Advance time beyond TTL.
	now = now.Add(6 * time.Minute)
	if _, ok := c.Get("gross revenue"); ok {
		t.Fatalf("expected cache entry to expire after TTL")
	}
}

func TestEmbedQuery_GracefulFallbackAndCaching(t *testing.T) {
	calls := 0
	srv := &Server{
		cfg: &config.Config{
			VectorSearchEnabled:   false,
			IngestionWorkerURL:    "http://worker.local",
			IngestionServiceToken: "tok",
		},
		httpClient: &http.Client{Transport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"model":"m","dim":2,"vectors":[[0.6,0.8]]}`)),
				Header:     make(http.Header),
			}, nil
		})},
		embedCache: newQueryEmbedCache(10, time.Minute),
	}

	// Disabled -> no HTTP call, returns false.
	if _, ok := srv.embedQuery(context.Background(), "pendapatan kotor"); ok || calls != 0 {
		t.Fatalf("expected disabled fallback without HTTP calls, ok=%v calls=%d", ok, calls)
	}

	// Enabled -> calls once, second call hits cache.
	srv.cfg.VectorSearchEnabled = true
	vec1, ok := srv.embedQuery(context.Background(), "pendapatan kotor")
	if !ok || len(vec1) != 2 || calls != 1 {
		t.Fatalf("expected first embed call to succeed, ok=%v calls=%d", ok, calls)
	}
	vec2, ok := srv.embedQuery(context.Background(), "PENDAPATAN   KOTOR")
	if !ok || len(vec2) != 2 || calls != 1 {
		t.Fatalf("expected second embed call to hit cache, ok=%v calls=%d", ok, calls)
	}

	// 503 from worker -> graceful fallback to false.
	srv.httpClient = &http.Client{Transport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Body:       io.NopCloser(strings.NewReader(`{"error":"embedding_unavailable"}`)),
			Header:     make(http.Header),
		}, nil
	})}
	if _, ok := srv.embedQuery(context.Background(), "new uncached query"); ok {
		t.Fatalf("expected 503 to fall back cleanly to false")
	}
}
