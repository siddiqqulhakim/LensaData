package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
)

// AuditEntry describes a single auditable mutation or security event.
type AuditEntry struct {
	Actor            *auth.DBUser
	ActorID          *uuid.UUID
	ActorEmail       string
	ActorDisplayName string
	Action           string
	ResourceType     string
	ResourceID       string
	Status           string // success | denied | failed (defaults to "success")
	Before           any
	After            any
	Metadata         map[string]any
}

var sensitiveKeyFragments = []string{
	"password",
	"private_key",
	"passphrase",
	"client_secret",
	"secrets_enc",
	"secret",
	"token",
	"authorization",
	"cookie",
	"credential",
	"api_key",
	"apikey",
}

func isSensitiveKey(k string) bool {
	low := strings.ToLower(strings.TrimSpace(k))
	if low == "" {
		return false
	}
	// Allow safe boolean/summary fields like "credentials_configured" or "has_secret".
	if strings.HasSuffix(low, "_configured") || strings.HasPrefix(low, "has_") {
		return false
	}
	for _, frag := range sensitiveKeyFragments {
		if strings.Contains(low, frag) {
			return true
		}
	}
	return false
}

// RedactSensitive recursively clones JSON-like structures and replaces any
// sensitive key values with "[REDACTED]".
func RedactSensitive(v any) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveKey(k) {
				out[k] = "[REDACTED]"
			} else {
				out[k] = RedactSensitive(val)
			}
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveKey(k) {
				out[k] = "[REDACTED]"
			} else {
				out[k] = val
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = RedactSensitive(item)
		}
		return out
	default:
		return v
	}
}

// normalizeAuditObject converts arbitrary Go values/structs into JSON-normalized
// maps (or values) with all sensitive keys redacted.
func normalizeAuditObject(v any) any {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil
	}
	return RedactSensitive(decoded)
}

// ComputeDiff computes a structured field-level diff {field: {old, new}} between
// two JSON-normalized objects after sensitive field redaction.
func ComputeDiff(before, after any) map[string]any {
	bNorm := normalizeAuditObject(before)
	aNorm := normalizeAuditObject(after)
	bMap, bOK := bNorm.(map[string]any)
	aMap, aOK := aNorm.(map[string]any)
	if !bOK && !aOK {
		return nil
	}
	if bMap == nil {
		bMap = map[string]any{}
	}
	if aMap == nil {
		aMap = map[string]any{}
	}
	diff := map[string]any{}
	computeMapDiff("", bMap, aMap, diff)
	if len(diff) == 0 {
		return nil
	}
	return diff
}

func computeMapDiff(prefix string, bMap, aMap, out map[string]any) {
	seen := map[string]struct{}{}
	for k := range bMap {
		seen[k] = struct{}{}
	}
	for k := range aMap {
		seen[k] = struct{}{}
	}
	for k := range seen {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		bv, bHas := bMap[k]
		av, aHas := aMap[k]
		if bHas && aHas {
			if reflect.DeepEqual(bv, av) {
				continue
			}
			// Recurse one level for nested JSON objects (e.g. connection_config).
			if bm, ok1 := bv.(map[string]any); ok1 {
				if am, ok2 := av.(map[string]any); ok2 && prefix == "" {
					computeMapDiff(fullKey, bm, am, out)
					continue
				}
			}
			out[fullKey] = map[string]any{"old": bv, "new": av}
		} else if bHas {
			out[fullKey] = map[string]any{"old": bv, "new": nil}
		} else {
			out[fullKey] = map[string]any{"old": nil, "new": av}
		}
	}
}

func normalizeAuditStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "denied":
		return "denied"
	case "failed":
		return "failed"
	default:
		return "success"
	}
}

// RecordAudit persists an enriched audit log entry with actor snapshot,
// request metadata, redacted before/after snapshots, and field-level diff.
func RecordAudit(ctx context.Context, dbtx sqlcdb.DBTX, entry AuditEntry) error {
	if dbtx == nil {
		return nil
	}
	return recordAuditQ(ctx, sqlcdb.New(dbtx), entry)
}

// recordAuditQ persists an enriched audit log entry using an existing *sqlcdb.Queries
// (bound to a transaction or pool).
func recordAuditQ(ctx context.Context, q *sqlcdb.Queries, entry AuditEntry) error {
	if q == nil {
		return nil
	}
	actor := entry.Actor
	if actor == nil {
		if ctxUser, ok := auth.UserFromContext(ctx); ok {
			actor = ctxUser
		}
	}

	var actorPg pgtype.UUID
	actorEmail := strings.TrimSpace(entry.ActorEmail)
	actorName := strings.TrimSpace(entry.ActorDisplayName)
	if entry.ActorID != nil {
		actorPg = pgUUID(*entry.ActorID)
	}
	if actor != nil {
		if !actorPg.Valid {
			actorPg = pgUUID(actor.ID)
		}
		if actorEmail == "" {
			actorEmail = actor.Email
		}
		if actorName == "" {
			actorName = actor.DisplayName
		}
	}

	meta := []byte("{}")
	if entry.Metadata != nil {
		if redacted := normalizeAuditObject(entry.Metadata); redacted != nil {
			if b, err := json.Marshal(redacted); err == nil {
				meta = b
			}
		}
	}

	var beforeJSON, afterJSON, diffJSON []byte
	bNorm := normalizeAuditObject(entry.Before)
	aNorm := normalizeAuditObject(entry.After)
	if bNorm != nil {
		if b, err := json.Marshal(bNorm); err == nil {
			beforeJSON = b
		}
	}
	if aNorm != nil {
		if b, err := json.Marshal(aNorm); err == nil {
			afterJSON = b
		}
	}
	if bNorm != nil || aNorm != nil {
		if d := ComputeDiff(bNorm, aNorm); len(d) > 0 {
			if b, err := json.Marshal(d); err == nil {
				diffJSON = b
			}
		}
	}

	_, err := q.InsertEnrichedAuditLog(ctx, sqlcdb.InsertEnrichedAuditLogParams{
		ActorUserID:      actorPg,
		ActorEmail:       textOrNull(actorEmail),
		ActorDisplayName: textOrNull(actorName),
		Action:           strings.TrimSpace(entry.Action),
		ResourceType:     strings.TrimSpace(entry.ResourceType),
		ResourceID:       textOrNull(entry.ResourceID),
		Metadata:         meta,
		BeforeState:      beforeJSON,
		AfterState:       afterJSON,
		Diff:             diffJSON,
		RequestID:        textOrNull(RequestIDFromContext(ctx)),
		IpAddress:        textOrNull(ClientIPFromContext(ctx)),
		UserAgent:        textOrNull(UserAgentFromContext(ctx)),
		Status:           normalizeAuditStatus(entry.Status),
	})
	return err
}

// SanitizeCSVCell neutralizes spreadsheet formula injection for exported CSV fields.
func SanitizeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	trimmed := strings.TrimLeft(s, " ")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + s
		}
	}
	return s
}
