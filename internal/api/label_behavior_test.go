package api_test

import (
	"net/http"
	"testing"
)

// TestLabelsCanBeSetOnImportedWorkOrders checks that labelling works the same
// way for work orders that arrived through the bulk import endpoint as for
// work orders created through the API.
func TestLabelsCanBeSetOnImportedWorkOrders(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/workorders/import", map[string]any{
		"records": []map[string]any{
			{
				"id":       "EXT-4711",
				"title":    "quarterly inspection",
				"site_id":  "SITE-NORTH",
				"asset_id": "AST-1001",
				"priority": "high",
				"status":   "scheduled",
			},
			{
				"id":      "EXT-4712",
				"title":   "lubricate bearings",
				"site_id": "SITE-SOUTH",
			},
		},
	})
	env.expectStatus(rec, http.StatusOK, "import work orders")

	var imported struct {
		Imported []string `json:"imported"`
		Skipped  []string `json:"skipped"`
	}
	env.decodeBody(rec, &imported)
	if len(imported.Imported) != 2 {
		t.Fatalf("imported = %v, want 2 rows", imported.Imported)
	}
	if len(imported.Skipped) != 0 {
		t.Fatalf("skipped = %v, want none", imported.Skipped)
	}

	for _, id := range []string{"EXT-4711", "EXT-4712"} {
		t.Run("label "+id, func(t *testing.T) {
			env := env.with(t)
			rec := env.do(http.MethodPut, "/api/workorders/"+id+"/labels", map[string]any{
				"key":   "crew",
				"value": "alpha",
			})
			env.expectStatus(rec, http.StatusOK, "set label on "+id)

			var labelled workOrderBody
			env.decodeBody(rec, &labelled)
			if labelled.Labels["crew"] != "alpha" {
				t.Fatalf("labels = %v, want crew=alpha", labelled.Labels)
			}

			rec = env.do(http.MethodPut, "/api/workorders/"+id+"/labels", map[string]any{
				"key":   "shift",
				"value": "night",
			})
			env.expectStatus(rec, http.StatusOK, "set second label on "+id)

			fetched := env.getWorkOrder(id)
			if fetched.Labels["crew"] != "alpha" || fetched.Labels["shift"] != "night" {
				t.Fatalf("labels after reload = %v, want crew=alpha and shift=night", fetched.Labels)
			}
		})
	}
}

// TestLabelsCanBeSetOnApiCreatedWorkOrders is the control case for labelling.
func TestLabelsCanBeSetOnApiCreatedWorkOrders(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/workorders", map[string]any{
		"title":   "fan bearing swap",
		"site_id": "SITE-NORTH",
	})
	env.expectStatus(rec, http.StatusCreated, "create work order")
	var created workOrderBody
	env.decodeBody(rec, &created)

	rec = env.do(http.MethodPut, "/api/workorders/"+created.ID+"/labels", map[string]any{
		"key":   "crew",
		"value": "bravo",
	})
	env.expectStatus(rec, http.StatusOK, "set label")

	var labelled workOrderBody
	env.decodeBody(rec, &labelled)
	if labelled.Labels["crew"] != "bravo" {
		t.Fatalf("labels = %v, want crew=bravo", labelled.Labels)
	}
}

// TestLabelRequestValidation covers the rejected label payloads.
func TestLabelRequestValidation(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPut, "/api/workorders/WO-0001/labels", map[string]any{"key": "  ", "value": "x"})
	env.expectStatus(rec, http.StatusBadRequest, "empty label key")

	rec = env.do(http.MethodPut, "/api/workorders/WO-0001/labels", map[string]any{"key": "zone", "value": ""})
	env.expectStatus(rec, http.StatusOK, "empty label value is allowed")
}
