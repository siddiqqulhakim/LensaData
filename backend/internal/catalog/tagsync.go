package catalog

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

// TagSlug normalizes a free-form tag name to a slug.
func TagSlug(raw string) string {
	s := nonAlnumRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw)), "_")
	return strings.Trim(s, "_")
}

// ClassificationCodeToTagFqn maps a legacy classification code to the unified tag fqn.
func ClassificationCodeToTagFqn(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "pii":
		return "pii.sensitive"
	case "public", "internal", "confidential", "restricted":
		return "sensitivity." + strings.ToLower(strings.TrimSpace(code))
	}
	return ""
}

// TagFqnToClassificationCode maps a system tag fqn back to the legacy classification code.
func TagFqnToClassificationCode(fqn string) (string, bool) {
	f := strings.ToLower(strings.TrimSpace(fqn))
	if f == "pii.sensitive" {
		return "pii", true
	}
	if strings.HasPrefix(f, "sensitivity.") {
		code := strings.TrimPrefix(f, "sensitivity.")
		switch code {
		case "public", "internal", "confidential", "restricted":
			return code, true
		}
	}
	return "", false
}

// SyncTagForClassification mirrors a legacy classification assignment into tag_assignments.
func SyncTagForClassification(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName, classificationCode, source string, propagatedFrom, createdBy pgtype.UUID) error {
	fqn := ClassificationCodeToTagFqn(classificationCode)
	if fqn == "" {
		return nil
	}
	tag, err := q.GetTagByFqn(ctx, fqn)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	_, err = q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
		AssetID:               assetID,
		ColumnName:            pgtype.Text{String: strings.TrimSpace(columnName), Valid: strings.TrimSpace(columnName) != ""},
		TagID:                 tag.ID,
		Source:                source,
		PropagatedFromAssetID: propagatedFrom,
		CreatedBy:             createdBy,
	})
	return err
}

// DeleteManualTagForClassification removes the manual tag assignment mirroring a removed classification.
func DeleteManualTagForClassification(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName, classificationCode string) error {
	fqn := ClassificationCodeToTagFqn(classificationCode)
	if fqn == "" {
		return nil
	}
	_, err := q.DeleteManualTagAssignmentByFqn(ctx, sqlcdb.DeleteManualTagAssignmentByFqnParams{
		AssetID: assetID, ColumnName: strings.TrimSpace(columnName), Fqn: fqn,
	})
	return err
}

// DeletePropagatedTagForClassification removes a propagated tag assignment mirroring a removed propagated classification.
func DeletePropagatedTagForClassification(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName, classificationCode string) error {
	fqn := ClassificationCodeToTagFqn(classificationCode)
	if fqn == "" {
		return nil
	}
	_, err := q.DeletePropagatedTagAssignmentByFqn(ctx, sqlcdb.DeletePropagatedTagAssignmentByFqnParams{
		AssetID: assetID, ColumnName: strings.TrimSpace(columnName), Fqn: fqn,
	})
	return err
}

// HasManualTagForClassification reports whether the target already has a manual tag assignment
// for the tag mirroring classificationCode.
func HasManualTagForClassification(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName, classificationCode string) (bool, error) {
	fqn := ClassificationCodeToTagFqn(classificationCode)
	if fqn == "" {
		return false, nil
	}
	return q.HasManualTagAssignmentByFqn(ctx, sqlcdb.HasManualTagAssignmentByFqnParams{
		AssetID: assetID, ColumnName: strings.TrimSpace(columnName), Fqn: fqn,
	})
}

// SyncGeneralTags replaces the manual general-group assignments of a target with the given
// free-form legacy tag names (asset-level or column-level).
func SyncGeneralTags(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, tags []string, source string) error {
	col := strings.TrimSpace(columnName)
	if _, err := q.DeleteManualGeneralTagAssignmentsForTarget(ctx, sqlcdb.DeleteManualGeneralTagAssignmentsForTargetParams{
		AssetID: assetID, ColumnName: col,
	}); err != nil {
		return err
	}
	if source == "" {
		source = "manual"
	}
	return insertGeneralTags(ctx, q, assetID, col, tags, source)
}

func insertGeneralTags(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, tags []string, source string) error {
	seen := map[string]bool{}
	for _, raw := range tags {
		slug := TagSlug(raw)
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		tag, err := q.UpsertGeneralTag(ctx, sqlcdb.UpsertGeneralTagParams{Slug: slug, Name: strings.TrimSpace(raw)})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return err
		}
		if _, err := q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
			AssetID:    assetID,
			ColumnName: pgtype.Text{String: columnName, Valid: columnName != ""},
			TagID:      tag.ID,
			Source:     source,
		}); err != nil {
			return err
		}
	}
	return nil
}

// SyncDbtTags upserts dbt-origin tags into the dbt group and assigns them (source = dbt).
// Manual assignments are never removed.
func SyncDbtTags(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, tags []string) error {
	col := strings.TrimSpace(columnName)
	seen := map[string]bool{}
	for _, raw := range tags {
		slug := TagSlug(raw)
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		tag, err := q.UpsertDbtTag(ctx, sqlcdb.UpsertDbtTagParams{Slug: slug, Name: strings.TrimSpace(raw)})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return err
		}
		if _, err := q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
			AssetID:    assetID,
			ColumnName: pgtype.Text{String: col, Valid: col != ""},
			TagID:      tag.ID,
			Source:     "dbt",
		}); err != nil {
			return err
		}
	}
	return nil
}

// MkClassificationTagSync returns the tag fqn mirror for the classification; exported helper used by tests.
func MkClassificationTagSync(code string) string { return ClassificationCodeToTagFqn(code) }