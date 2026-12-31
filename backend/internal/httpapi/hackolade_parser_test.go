package httpapi

import "testing"

func TestParseHackoladeJSON_ValidAndCleanup(t *testing.T) {
	sample := []byte(`{
		"modelName": "Equipment_v2",
		"description": "Fleet ER model",
		"dbVendor": "Snowflake",
		"modelingMethodology": "Relational",
		"buckets": [
			{"GUID": "b-1", "name": "Equipment", "backgroundColor": {"r": 129, "g": 212, "b": 250, "a": 1}},
			{"GUID": "b-2", "name": "Operation", "backgroundColor": {"r": 165, "g": 214, "b": 167, "a": 1}}
		],
		"collections": [
			{
				"GUID": "e-1",
				"collectionName": "TBL_DP_EQUIPMENTS_HAULAGE",
				"bucketId": "b-1",
				"description": "Master haulage",
				"properties": [
					{"GUID": "c-1", "name": "EQUIPMENT_SK", "type": "string", "childType": "varchar", "length": 32, "primaryKey": true, "required": true},
					{"GUID": "c-2", "name": "JIGSAW_EQUIPMENT_ID", "type": "numeric", "childType": "number", "precision": 38, "scale": 0, "unique": true, "required": true}
				]
			},
			{
				"GUID": "e-2",
				"collectionName": "TBL_DP_F_GPS_SEC\u00a0",
				"bucketId": "b-2",
				"properties": [
					{"GUID": "c-3", "name": "EQUIPMENT_ID", "type": "numeric", "childType": "number", "precision": 38, "scale": 0, "required": true},
					{"GUID": "c-4", "name": "RECORDED_AT", "type": "datetime", "childType": "timestamp_tz", "tPrecision": 9}
				]
			}
		],
		"relationships": [
			{
				"GUID": "r-1",
				"name": "logical_equipment_to_gps",
				"parentCollection": "e-1",
				"childCollection": "e-2",
				"parentField": [["e-1", "c-2"]],
				"childField": [["e-2", "c-3"]],
				"parentCardinality": "0..1",
				"childCardinality": "0..n",
				"description": "Logical equipment association, NOT a physical FK."
			}
		],
		"diagramViews": [
			{"GUID": "v-1", "name": "equipment_haul", "entities": ["e-1", "e-2"]}
		]
	}`)

	m, err := ParseHackoladeJSON(sample)
	if err != nil {
		t.Fatalf("ParseHackoladeJSON: %v", err)
	}
	if m.ModelName != "Equipment_v2" || m.DBVendor != "Snowflake" {
		t.Fatalf("unexpected header: %+v", m)
	}
	if len(m.Buckets) != 2 || m.Buckets[0].Color != "rgb(129, 212, 250)" {
		t.Fatalf("unexpected buckets: %+v", m.Buckets)
	}
	if len(m.Entities) != 2 {
		t.Fatalf("entities = %d, want 2", len(m.Entities))
	}
	// NBSP trimmed cleanly
	if m.Entities[1].Name != "TBL_DP_F_GPS_SEC" {
		t.Fatalf("entity[1].Name = %q, want TBL_DP_F_GPS_SEC", m.Entities[1].Name)
	}
	if m.Entities[0].Columns[0].DataType != "VARCHAR(32)" || !m.Entities[0].Columns[0].IsPK {
		t.Fatalf("unexpected pk col: %+v", m.Entities[0].Columns[0])
	}
	if m.Entities[0].Columns[1].DataType != "NUMBER(38,0)" || !m.Entities[0].Columns[1].IsUnique {
		t.Fatalf("unexpected num col: %+v", m.Entities[0].Columns[1])
	}
	// Child FK marked automatically from relationship
	if !m.Entities[1].Columns[0].IsFK {
		t.Fatalf("expected child relationship column to be marked is_fk=true")
	}
	if m.Entities[1].Columns[1].DataType != "TIMESTAMP_TZ(9)" {
		t.Fatalf("unexpected timestamp col: %+v", m.Entities[1].Columns[1])
	}
	if len(m.Relations) != 1 || !m.Relations[0].IsLogical || m.Relations[0].ParentCardinality != "0..1" || m.Relations[0].ChildCardinality != "0..n" {
		t.Fatalf("unexpected relations: %+v", m.Relations)
	}
	if len(m.Views) != 1 || m.Views[0].Name != "equipment_haul" || len(m.Views[0].EntityIDs) != 2 {
		t.Fatalf("unexpected diagram views: %+v", m.Views)
	}
}

func TestParseHackoladeJSON_RejectsInvalid(t *testing.T) {
	if _, err := ParseHackoladeJSON([]byte(`not json`)); err == nil {
		t.Fatalf("expected error on malformed JSON")
	}
	if _, err := ParseHackoladeJSON([]byte(`{"modelName":"Empty","collections":[]}`)); err == nil {
		t.Fatalf("expected error on empty collections")
	}
}
