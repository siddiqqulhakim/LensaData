package httpapi

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"lensadata/backend/internal/catalog"
)

//go:embed schema/ingestion-schema.json
var schemaFS embed.FS

// IngestionStore persists validated ingestion events.
type IngestionStore interface {
	InsertIngestionAudit(ctx context.Context, resourceID string, payload json.RawMessage) (string, error)
	ProcessEvent(ctx context.Context, resourceID string, payload json.RawMessage, dbt *catalog.DbtFacet, queries *catalog.QueriesFacet, snowflake *catalog.SnowflakeFacet, runID, producer, eventType string) (auditID string, assets, edges, colEdges, stale int, err error)
}

// IngestionHandler validates ingestion events and records them.
type IngestionHandler struct {
	compiled *jsonschema.Schema
	store    IngestionStore
	token    string
	logger   Logger
}

// Logger is minimal logging interface.
type Logger interface {
	Error(msg string, args ...any)
	Info(msg string, args ...any)
}

const maxIngestionBodyBytes = 1 << 20 // 1 MiB

// NewIngestionHandler compiles the embedded schema and returns a handler.
func NewIngestionHandler(store IngestionStore, serviceToken string, logger Logger) (*IngestionHandler, error) {
	raw, err := schemaFS.ReadFile("schema/ingestion-schema.json")
	if err != nil {
		return nil, err
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("ingestion-schema.json", doc); err != nil {
		return nil, err
	}
	sch, err := c.Compile("ingestion-schema.json")
	if err != nil {
		return nil, err
	}
	return &IngestionHandler{compiled: sch, store: store, token: serviceToken, logger: logger}, nil
}

// ServeHTTP handles POST /api/v1/ingestion/events.
func (h *IngestionHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST")
		return
	}
	provided := bearerToken(r)
	if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(h.token)) != 1 {
		WriteError(w, r, http.StatusUnauthorized, "unauthorized", "Invalid service token")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxIngestionBodyBytes+1))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Failed to read body")
		return
	}
	if len(body) > maxIngestionBodyBytes {
		WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "Payload exceeds 1 MiB")
		return
	}

	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	var payload any
	if err := dec.Decode(&payload); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "Body is not valid JSON")
		return
	}

	if err := h.compiled.Validate(payload); err != nil {
		details := schemaErrors(err)
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Payload failed schema validation", details...)
		return
	}

	resourceID, runID, producer, eventType, dbt, queries, snowflake, err := extractDbtFacet(body)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}

	auditID, assets, edges, colEdges, stale, err := h.store.ProcessEvent(r.Context(), resourceID, body, dbt, queries, snowflake, runID, producer, eventType)
	if err != nil {
		h.logger.Error("ingestion_process_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record ingestion event")
		return
	}
	WriteJSON(w, http.StatusAccepted, map[string]any{
		"accepted":              true,
		"audit_log_id":          auditID,
		"assets_upserted":       assets,
		"edges_upserted":        edges,
		"column_edges_upserted": colEdges,
		"assets_stale":          stale,
	})
}

type rawEvent struct {
	EventType string `json:"event_type"`
	RunID     string `json:"run_id"`
	Producer  string `json:"producer"`
	Metadata  struct {
		LensadataDbt       *catalog.DbtFacet       `json:"lensadata_dbt"`
		LensadataQueries   *catalog.QueriesFacet   `json:"lensadata_queries"`
		LensadataSnowflake *catalog.SnowflakeFacet `json:"lensadata_snowflake"`
	} `json:"metadata"`
}

func extractDbtFacet(body []byte) (resourceID, runID, producer, eventType string, dbt *catalog.DbtFacet, queries *catalog.QueriesFacet, snowflake *catalog.SnowflakeFacet, err error) {
	var ev rawEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return "", "", "", "", nil, nil, nil, errors.New("invalid JSON body")
	}
	return ev.RunID, ev.RunID, ev.Producer, ev.EventType, ev.Metadata.LensadataDbt, ev.Metadata.LensadataQueries, ev.Metadata.LensadataSnowflake, nil
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}

func schemaErrors(err error) []ErrorDetail {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []ErrorDetail{{Message: err.Error()}}
	}
	var out []ErrorDetail
	var walk func(e *jsonschema.ValidationError, path string)
	walk = func(e *jsonschema.ValidationError, path string) {
		p := path
		if len(e.InstanceLocation) > 0 {
			seg := strings.Join(e.InstanceLocation, "/")
			if p == "" {
				p = "/" + seg
			} else {
				p = p + "/" + seg
			}
		}
		if len(e.Causes) == 0 {
			out = append(out, ErrorDetail{Path: p, Message: e.Error()})
			return
		}
		for _, c := range e.Causes {
			walk(c, p)
		}
	}
	walk(ve, "")
	if len(out) == 0 {
		out = append(out, ErrorDetail{Message: ve.Error()})
	}
	return out
}
