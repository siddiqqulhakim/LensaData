package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// HackoladeERDModel is the normalized ER diagram model extracted from a Hackolade
// .hck.json file and stored in documentation_items.content_json.
type HackoladeERDModel struct {
	ModelName   string                  `json:"model_name"`
	Description string                  `json:"description,omitempty"`
	DBVendor    string                  `json:"db_vendor,omitempty"`
	Methodology string                  `json:"methodology,omitempty"`
	Buckets     []HackoladeBucket       `json:"buckets"`
	Entities    []HackoladeEntity       `json:"entities"`
	Relations   []HackoladeRelationship `json:"relationships"`
	Views       []HackoladeDiagramView  `json:"diagram_views"`
}

type HackoladeBucket struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color,omitempty"`
	Description string `json:"description,omitempty"`
}

type HackoladeColumn struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DataType    string `json:"data_type"`
	IsPK        bool   `json:"is_pk"`
	IsFK        bool   `json:"is_fk"`
	IsRequired  bool   `json:"is_required"`
	IsUnique    bool   `json:"is_unique"`
	Description string `json:"description,omitempty"`
}

type HackoladeEntity struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	BucketID    string            `json:"bucket_id,omitempty"`
	BucketName  string            `json:"bucket_name,omitempty"`
	Description string            `json:"description,omitempty"`
	Columns     []HackoladeColumn `json:"columns"`
}

type HackoladeRelationship struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	ParentEntityID    string   `json:"parent_entity_id"`
	ParentEntityName  string   `json:"parent_entity_name"`
	ChildEntityID     string   `json:"child_entity_id"`
	ChildEntityName   string   `json:"child_entity_name"`
	ParentColumns     []string `json:"parent_columns"`
	ChildColumns      []string `json:"child_columns"`
	ParentCardinality string   `json:"parent_cardinality"`
	ChildCardinality  string   `json:"child_cardinality"`
	IsLogical         bool     `json:"is_logical"`
	Description       string   `json:"description,omitempty"`
}

type HackoladeDiagramView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	EntityIDs []string `json:"entity_ids"`
}

// Raw Hackolade .hck.json decoding structures.
type rawHackoladeFile struct {
	ModelName           string                  `json:"modelName"`
	Description         string                  `json:"description"`
	DBVendor            string                  `json:"dbVendor"`
	AppTarget           string                  `json:"appTarget"`
	ModelingMethodology string                  `json:"modelingMethodology"`
	Buckets             []rawHackoladeBucket    `json:"buckets"`
	Collections         []rawHackoladeEntity    `json:"collections"`
	Relationships       []rawHackoladeRel       `json:"relationships"`
	DiagramViews        []rawHackoladeDiagView  `json:"diagramViews"`
}

type rawHackoladeColor struct {
	R int     `json:"r"`
	G int     `json:"g"`
	B int     `json:"b"`
	A float64 `json:"a"`
}

type rawHackoladeBucket struct {
	GUID            string             `json:"GUID"`
	Name            string             `json:"name"`
	Description     string             `json:"description"`
	IsActivated     *bool              `json:"isActivated"`
	BackgroundColor *rawHackoladeColor `json:"backgroundColor"`
}

type rawHackoladeProp struct {
	GUID                string `json:"GUID"`
	Name                string `json:"name"`
	Type                string `json:"type"`
	ChildType           string `json:"childType"`
	Length              any    `json:"length"`
	Precision           any    `json:"precision"`
	Scale               any    `json:"scale"`
	TPrecision          any    `json:"tPrecision"`
	PrimaryKey          bool   `json:"primaryKey"`
	CompositePrimaryKey bool   `json:"compositePrimaryKey"`
	Required            bool   `json:"required"`
	Unique              bool   `json:"unique"`
	IsActivated         *bool  `json:"isActivated"`
	Description         string `json:"description"`
}

type rawHackoladeEntity struct {
	GUID           string             `json:"GUID"`
	CollectionName string             `json:"collectionName"`
	BucketID       string             `json:"bucketId"`
	Description    string             `json:"description"`
	IsActivated    *bool              `json:"isActivated"`
	Properties     []rawHackoladeProp `json:"properties"`
}

type rawHackoladeRel struct {
	GUID              string     `json:"GUID"`
	Name              string     `json:"name"`
	RelationshipType  string     `json:"relationshipType"`
	ParentCollection  string     `json:"parentCollection"`
	ChildCollection   string     `json:"childCollection"`
	ParentField       [][]string `json:"parentField"`
	ChildField        [][]string `json:"childField"`
	ParentCardinality string     `json:"parentCardinality"`
	ChildCardinality  string     `json:"childCardinality"`
	IsActivated       *bool      `json:"isActivated"`
	Description       string     `json:"description"`
}

type rawHackoladeDiagView struct {
	GUID     string   `json:"GUID"`
	Name     string   `json:"name"`
	Entities []string `json:"entities"`
}

func cleanHckName(s string) string {
	// Hackolade exports occasionally include non-breaking spaces (\u00a0) in names.
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.TrimSpace(s)
}

func formatHckDataType(p rawHackoladeProp) string {
	base := strings.TrimSpace(p.ChildType)
	if base == "" {
		base = strings.TrimSpace(p.Type)
	}
	if base == "" {
		return "UNKNOWN"
	}
	upper := strings.ToUpper(base)
	numStr := func(v any) string {
		if v == nil {
			return ""
		}
		switch t := v.(type) {
		case float64:
			return fmt.Sprintf("%.0f", t)
		case int:
			return fmt.Sprintf("%d", t)
		case string:
			return strings.TrimSpace(t)
		default:
			return ""
		}
	}
	prec := numStr(p.Precision)
	scale := numStr(p.Scale)
	length := numStr(p.Length)
	tprec := numStr(p.TPrecision)

	if prec != "" && scale != "" {
		return fmt.Sprintf("%s(%s,%s)", upper, prec, scale)
	}
	if prec != "" {
		return fmt.Sprintf("%s(%s)", upper, prec)
	}
	if tprec != "" {
		return fmt.Sprintf("%s(%s)", upper, tprec)
	}
	if length != "" && length != "16777216" {
		return fmt.Sprintf("%s(%s)", upper, length)
	}
	return upper
}

// ParseHackoladeJSON parses and normalizes a Hackolade .hck.json export into a
// lightweight ER diagram model ready for interactive rendering.
func ParseHackoladeJSON(data []byte) (*HackoladeERDModel, error) {
	var raw rawHackoladeFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("invalid JSON file: %w", err)
	}
	if len(raw.Collections) == 0 {
		return nil, errors.New("Hackolade file contains no collections/entities")
	}

	vendor := strings.TrimSpace(raw.DBVendor)
	if vendor == "" {
		vendor = strings.TrimSpace(raw.AppTarget)
	}

	model := &HackoladeERDModel{
		ModelName:   cleanHckName(raw.ModelName),
		Description: strings.TrimSpace(raw.Description),
		DBVendor:    vendor,
		Methodology: strings.TrimSpace(raw.ModelingMethodology),
		Buckets:     make([]HackoladeBucket, 0, len(raw.Buckets)),
		Entities:    make([]HackoladeEntity, 0, len(raw.Collections)),
		Relations:   make([]HackoladeRelationship, 0, len(raw.Relationships)),
		Views:       make([]HackoladeDiagramView, 0, len(raw.DiagramViews)),
	}
	if model.ModelName == "" {
		model.ModelName = "Hackolade ER Model"
	}

	bucketNameByID := map[string]string{}
	for _, b := range raw.Buckets {
		if b.IsActivated != nil && !*b.IsActivated {
			continue
		}
		name := cleanHckName(b.Name)
		if b.GUID == "" || name == "" {
			continue
		}
		color := ""
		if b.BackgroundColor != nil {
			color = fmt.Sprintf("rgb(%d, %d, %d)", b.BackgroundColor.R, b.BackgroundColor.G, b.BackgroundColor.B)
		}
		bucketNameByID[b.GUID] = name
		model.Buckets = append(model.Buckets, HackoladeBucket{
			ID:          b.GUID,
			Name:        name,
			Color:       color,
			Description: strings.TrimSpace(b.Description),
		})
	}

	entityIdxByID := map[string]int{}
	colNameByKey := map[string]string{} // entityID::colID -> colName
	colIdxByKey := map[string]int{}     // entityID::colID -> index in entity.Columns

	for _, c := range raw.Collections {
		if c.IsActivated != nil && !*c.IsActivated {
			continue
		}
		name := cleanHckName(c.CollectionName)
		if c.GUID == "" || name == "" {
			continue
		}
		cols := make([]HackoladeColumn, 0, len(c.Properties))
		for _, p := range c.Properties {
			if p.IsActivated != nil && !*p.IsActivated {
				continue
			}
			cname := cleanHckName(p.Name)
			if cname == "" {
				continue
			}
			col := HackoladeColumn{
				ID:          p.GUID,
				Name:        cname,
				DataType:    formatHckDataType(p),
				IsPK:        p.PrimaryKey || p.CompositePrimaryKey,
				IsRequired:  p.Required || p.PrimaryKey || p.CompositePrimaryKey,
				IsUnique:    p.Unique,
				Description: strings.TrimSpace(p.Description),
			}
			if p.GUID != "" {
				key := c.GUID + "::" + p.GUID
				colNameByKey[key] = cname
				colIdxByKey[key] = len(cols)
			}
			cols = append(cols, col)
		}
		entityIdxByID[c.GUID] = len(model.Entities)
		model.Entities = append(model.Entities, HackoladeEntity{
			ID:          c.GUID,
			Name:        name,
			BucketID:    c.BucketID,
			BucketName:  bucketNameByID[c.BucketID],
			Description: strings.TrimSpace(c.Description),
			Columns:     cols,
		})
	}

	if len(model.Entities) == 0 {
		return nil, errors.New("Hackolade file contains no active entities")
	}

	resolveFields := func(entityID string, pairs [][]string, markFK bool) []string {
		out := make([]string, 0, len(pairs))
		for _, pair := range pairs {
			if len(pair) < 2 {
				continue
			}
			eID := pair[0]
			if eID == "" {
				eID = entityID
			}
			fID := pair[len(pair)-1]
			key := eID + "::" + fID
			if cname, ok := colNameByKey[key]; ok {
				out = append(out, cname)
				if markFK {
					if entIdx, okE := entityIdxByID[eID]; okE {
						if colIdx, okC := colIdxByKey[key]; okC {
							model.Entities[entIdx].Columns[colIdx].IsFK = true
						}
					}
				}
			}
		}
		return out
	}

	for _, r := range raw.Relationships {
		if r.IsActivated != nil && !*r.IsActivated {
			continue
		}
		pIdx, okP := entityIdxByID[r.ParentCollection]
		cIdx, okC := entityIdxByID[r.ChildCollection]
		if !okP || !okC {
			continue
		}
		relName := cleanHckName(r.Name)
		desc := strings.TrimSpace(r.Description)
		lowName := strings.ToLower(relName)
		lowDesc := strings.ToLower(desc)
		isLogical := strings.HasPrefix(lowName, "logical_") ||
			strings.Contains(lowDesc, "not a physical fk") ||
			strings.Contains(lowDesc, "logical ")

		pCols := resolveFields(r.ParentCollection, r.ParentField, false)
		cCols := resolveFields(r.ChildCollection, r.ChildField, true)
		model.Relations = append(model.Relations, HackoladeRelationship{
			ID:                r.GUID,
			Name:              relName,
			ParentEntityID:    r.ParentCollection,
			ParentEntityName:  model.Entities[pIdx].Name,
			ChildEntityID:     r.ChildCollection,
			ChildEntityName:   model.Entities[cIdx].Name,
			ParentColumns:     pCols,
			ChildColumns:      cCols,
			ParentCardinality: strings.TrimSpace(r.ParentCardinality),
			ChildCardinality:  strings.TrimSpace(r.ChildCardinality),
			IsLogical:         isLogical,
			Description:       desc,
		})
	}

	for _, dv := range raw.DiagramViews {
		name := cleanHckName(dv.Name)
		if name == "" {
			continue
		}
		validIDs := make([]string, 0, len(dv.Entities))
		for _, eid := range dv.Entities {
			if _, ok := entityIdxByID[eid]; ok {
				validIDs = append(validIDs, eid)
			}
		}
		if len(validIDs) == 0 {
			continue
		}
		model.Views = append(model.Views, HackoladeDiagramView{
			ID:        dv.GUID,
			Name:      name,
			EntityIDs: validIDs,
		})
	}

	return model, nil
}
