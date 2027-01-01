package httpapi

import (
	"bytes"
	"context"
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
	ProcessEvent(ctx context.Context, resourceID string, payload json.RawMessage, dbt *catalog.DbtFacet, queries *catalog.QueriesFacet, snowflake *catalog.SnowflakeFacet, powerbi *catalog.PowerbiFacet, runID, producer, eventType string) (auditID string, assets, edges, colEdges, stale int, err error)
	AppendRunLog(ctx context.Context, runID, level, logger, message string, extra map[string]any)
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
	Debug(msg string, args ...any)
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
	if !verifyServiceToken(r, h.token) {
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

	dec := json.NewDecoder(bytes.NewReader(body))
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

	resourceID, runID, producer, eventType, dbt, queries, snowflake, powerbi, err := extractIngestionFacets(body)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}

	auditID, assets, edges, colEdges, stale, err := h.store.ProcessEvent(r.Context(), resourceID, body, dbt, queries, snowflake, powerbi, runID, producer, eventType)
	if err != nil {
		h.store.AppendRunLog(r.Context(), runID, "error", "api.ingestion", "api_event_failed", map[string]any{
			"event_type": eventType, "error": err.Error(),
		})
		h.logger.Error("ingestion_process_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record ingestion event")
		return
	}
	h.logger.Debug("ingestion_event_processed",
		"request_id", RequestIDFromContext(r.Context()),
		"run_id", runID,
		"event_type", eventType,
		"assets_upserted", assets,
		"edges_upserted", edges,
		"column_edges_upserted", colEdges,
		"assets_stale", stale,
	)
	if runID != "" {
		extra := map[string]any{
			"event_type": eventType, "assets_upserted": assets, "edges_upserted": edges,
			"column_edges_upserted": colEdges, "assets_stale": stale,
		}
		if dbt != nil {
			extra["facet"] = "dbt"
			extra["batch_index"] = dbt.BatchIndex
			extra["batch_total"] = dbt.BatchTotal
			extra["assets"] = len(dbt.Assets)
		} else if snowflake != nil {
			extra["facet"] = "snowflake"
			extra["batch_index"] = snowflake.BatchIndex
			extra["batch_total"] = snowflake.BatchTotal
			extra["assets"] = len(snowflake.Assets)
		} else if powerbi != nil {
			extra["facet"] = "powerbi"
			extra["batch_index"] = powerbi.BatchIndex
			extra["batch_total"] = powerbi.BatchTotal
			extra["assets"] = len(powerbi.Assets)
		} else if queries != nil {
			extra["facet"] = "queries"
			extra["queries"] = len(queries.Queries)
		}
		h.store.AppendRunLog(r.Context(), runID, "info", "api.ingestion", "api_event_processed", extra)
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
		LensadataPowerbi   *catalog.PowerbiFacet   `json:"lensadata_powerbi"`
	} `json:"metadata"`
}

func extractIngestionFacets(body []byte) (resourceID, runID, producer, eventType string, dbt *catalog.DbtFacet, queries *catalog.QueriesFacet, snowflake *catalog.SnowflakeFacet, powerbi *catalog.PowerbiFacet, err error) {
	var ev rawEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return "", "", "", "", nil, nil, nil, nil, errors.New("invalid JSON body")
	}
	return ev.RunID, ev.RunID, ev.Producer, ev.EventType, ev.Metadata.LensadataDbt, ev.Metadata.LensadataQueries, ev.Metadata.LensadataSnowflake, ev.Metadata.LensadataPowerbi, nil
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
