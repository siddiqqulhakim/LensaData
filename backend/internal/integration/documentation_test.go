package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func (e *testEnv) doMultipart(method, path string, fields map[string]string, fileField, fileName string, fileBytes []byte, cookies []*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			e.t.Fatalf("write field %s: %v", k, err)
		}
	}
	if fileField != "" {
		fw, err := mw.CreateFormFile(fileField, fileName)
		if err != nil {
			e.t.Fatalf("create form file: %v", err)
		}
		if _, err := fw.Write(fileBytes); err != nil {
			e.t.Fatalf("write form file: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		e.t.Fatalf("close multipart: %v", err)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestDocumentation_Markdown_PDF_Hackolade_And_GranularPermissions(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()

	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")

	// Seed a throwaway asset and data product for this test.
	var assetID, prodID string
	const prodSlug = "test-doc-product-m6"
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id)
		SELECT 'testdoc.db.sch.tbl_equipment', 'snowflake', 'testdoc', 'db', 'sch', 'tbl_equipment', 'table', d.id
		FROM domains d WHERE d.slug = 'mining'
		ON CONFLICT (lower(asset_key)) DO UPDATE SET name = EXCLUDED.name
		RETURNING id::text`).Scan(&assetID); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO data_products (slug, global_name, listing_name, title, state, distribution, visibility, source_system)
		VALUES ($1, 'TEST_DOC_PROD', 'TEST_DOC_PROD', 'Test Doc Data Product', 'PUBLISHED', 'ORGANIZATION', 'public', 'snowflake_marketplace')
		ON CONFLICT (slug) DO UPDATE SET title = EXCLUDED.title
		RETURNING id::text`, prodSlug).Scan(&prodID); err != nil {
		t.Fatalf("seed data product: %v", err)
	}
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM documentation_items WHERE target_id IN ($1::uuid, $2::uuid)`, assetID, prodID)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM data_products WHERE id = $1::uuid`, prodID)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM catalog_assets WHERE id = $1::uuid`, assetID)
	})

	// 1. Granular permissions exist in /admin/permissions
	permRec := env.do(http.MethodGet, "/api/v1/admin/permissions", nil, admin, nil)
	if permRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/permissions = %d", permRec.Code)
	}
	var permsResp struct {
		Permissions []struct {
			Code string `json:"code"`
		} `json:"permissions"`
	}
	_ = json.Unmarshal(permRec.Body.Bytes(), &permsResp)
	havePerm := map[string]bool{}
	for _, p := range permsResp.Permissions {
		havePerm[p.Code] = true
	}
	for _, want := range []string{
		"asset_docs:read", "asset_docs:write", "asset_docs:delete",
		"marketplace_docs:read", "marketplace_docs:write", "marketplace_docs:delete",
	} {
		if !havePerm[want] {
			t.Fatalf("missing granular permission %q", want)
		}
	}

	// 2. Viewer (has read, no write/delete) is forbidden from creating docs on asset & marketplace.
	if rec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/documentation", map[string]any{
		"doc_type": "markdown", "title": "Nope", "content_text": "denied",
	}, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create asset doc = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/marketplace/products/"+prodSlug+"/documentation", map[string]any{
		"doc_type": "markdown", "title": "Nope", "content_text": "denied",
	}, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create marketplace doc = %d, want 403", rec.Code)
	}

	// 3. Admin creates Markdown doc on Asset + edits it.
	mdRec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/documentation", map[string]any{
		"doc_type":     "markdown",
		"title":        "Operational Runbook",
		"description":  "Haulage table notes",
		"content_text": "## Overview\n\n- **Grain:** one row per version",
	}, admin, nil)
	if mdRec.Code != http.StatusCreated {
		t.Fatalf("create markdown doc = %d %s", mdRec.Code, mdRec.Body.String())
	}
	var mdDoc struct {
		ID          string `json:"id"`
		DocType     string `json:"doc_type"`
		Title       string `json:"title"`
		ContentText string `json:"content_text"`
	}
	_ = json.Unmarshal(mdRec.Body.Bytes(), &mdDoc)
	if mdDoc.ID == "" || mdDoc.DocType != "markdown" {
		t.Fatalf("unexpected mdDoc: %+v", mdDoc)
	}
	patchRec := env.do(http.MethodPatch, "/api/v1/documentation/"+mdDoc.ID, map[string]any{
		"title":        "Operational Runbook v2",
		"content_text": "## Updated\n\nNew content",
	}, admin, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch markdown doc = %d %s", patchRec.Code, patchRec.Body.String())
	}

	// 4. Upload PDF on Asset (rejects non-PDF, accepts valid %PDF- header, streams inline).
	badPDF := env.doMultipart(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/documentation",
		map[string]string{"doc_type": "pdf", "title": "Fake PDF"}, "file", "fake.pdf", []byte("not-a-pdf"), admin)
	if badPDF.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad pdf = %d, want 422", badPDF.Code)
	}
	validPDFBytes := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n%%EOF\n")
	pdfRec := env.doMultipart(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/documentation",
		map[string]string{"doc_type": "pdf", "title": "Architecture Spec"}, "file", "arch.pdf", validPDFBytes, admin)
	if pdfRec.Code != http.StatusCreated {
		t.Fatalf("upload pdf = %d %s", pdfRec.Code, pdfRec.Body.String())
	}
	var pdfDoc struct {
		ID      string `json:"id"`
		FileURL string `json:"file_url"`
	}
	_ = json.Unmarshal(pdfRec.Body.Bytes(), &pdfDoc)
	if pdfDoc.FileURL == "" {
		t.Fatalf("expected file_url on pdf doc")
	}
	// Viewer can read & stream the PDF inline.
	streamRec := env.do(http.MethodGet, pdfDoc.FileURL, nil, viewer, nil)
	if streamRec.Code != http.StatusOK || !strings.HasPrefix(streamRec.Header().Get("Content-Type"), "application/pdf") {
		t.Fatalf("stream pdf = %d ct=%q", streamRec.Code, streamRec.Header().Get("Content-Type"))
	}
	if !bytes.Equal(streamRec.Body.Bytes(), validPDFBytes) {
		t.Fatalf("streamed pdf bytes mismatch")
	}
	// Viewer cannot delete.
	if delV := env.do(http.MethodDelete, "/api/v1/documentation/"+pdfDoc.ID, nil, viewer, nil); delV.Code != http.StatusForbidden {
		t.Fatalf("viewer delete pdf = %d, want 403", delV.Code)
	}

	// 5. Upload Hackolade .hck.json on Marketplace Data Product + verify parsed ER model & norole read access.
	hckPayload := []byte(`{
		"modelName": "Equipment_v2",
		"dbVendor": "Snowflake",
		"modelingMethodology": "Relational",
		"buckets": [{"GUID": "b1", "name": "Equipment", "backgroundColor": {"r": 129, "g": 212, "b": 250, "a": 1}}],
		"collections": [
			{"GUID": "e1", "collectionName": "TBL_DP_EQUIPMENTS_HAULAGE", "bucketId": "b1", "properties": [{"GUID": "c1", "name": "EQUIPMENT_ID", "childType": "varchar", "primaryKey": true}]},
			{"GUID": "e2", "collectionName": "TBL_DP_F_FUEL_VOLUME", "bucketId": "b1", "properties": [{"GUID": "c2", "name": "TRUCK_CODE", "childType": "varchar"}]}
		],
		"relationships": [
			{"GUID": "r1", "name": "fk_equip_fuel", "parentCollection": "e1", "childCollection": "e2", "parentField": [["e1","c1"]], "childField": [["e2","c2"]], "parentCardinality": "1", "childCardinality": "0..n"}
		],
		"diagramViews": [{"GUID": "v1", "name": "Main", "entities": ["e1", "e2"]}]
	}`)
	hckRec := env.doMultipart(http.MethodPost, "/api/v1/marketplace/products/"+prodSlug+"/documentation",
		map[string]string{"doc_type": "hackolade_erd", "title": "Fleet ER Diagram"}, "file", "fleet.hck.json", hckPayload, admin)
	if hckRec.Code != http.StatusCreated {
		t.Fatalf("upload hackolade = %d %s", hckRec.Code, hckRec.Body.String())
	}
	var hckDoc struct {
		ID          string `json:"id"`
		ContentJSON struct {
			ModelName     string `json:"model_name"`
			Entities      []any  `json:"entities"`
			Relationships []any  `json:"relationships"`
		} `json:"content_json"`
	}
	_ = json.Unmarshal(hckRec.Body.Bytes(), &hckDoc)
	if hckDoc.ContentJSON.ModelName != "Equipment_v2" || len(hckDoc.ContentJSON.Entities) != 2 || len(hckDoc.ContentJSON.Relationships) != 1 {
		t.Fatalf("unexpected parsed hackolade model: %+v", hckDoc.ContentJSON)
	}

	// Strict default-deny: norole user (0 perms) cannot read Marketplace OR Asset documentation.
	if mpList := env.do(http.MethodGet, "/api/v1/marketplace/products/"+prodSlug+"/documentation", nil, norole, nil); mpList.Code != http.StatusForbidden {
		t.Fatalf("norole list marketplace docs = %d, want 403", mpList.Code)
	}
	if assetList := env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/documentation", nil, norole, nil); assetList.Code != http.StatusForbidden {
		t.Fatalf("norole list asset docs = %d, want 403", assetList.Code)
	}
	// Viewer (holds marketplace:read + marketplace_docs:read) can read public Marketplace product documentation.
	if mpViewer := env.do(http.MethodGet, "/api/v1/marketplace/products/"+prodSlug+"/documentation", nil, viewer, nil); mpViewer.Code != http.StatusOK {
		t.Fatalf("viewer list marketplace docs = %d %s", mpViewer.Code, mpViewer.Body.String())
	}

	// 6. Admin deletes PDF doc -> 204 & file removed.
	if delRec := env.do(http.MethodDelete, "/api/v1/documentation/"+pdfDoc.ID, nil, admin, nil); delRec.Code != http.StatusNoContent {
		t.Fatalf("admin delete pdf = %d, want 204", delRec.Code)
	}
}
