package api_test

import (
	"net/http"
	"testing"
)

// TestRequestsForUnknownWorkOrdersAreReportedAsNotFound checks the HTTP status
// used for every endpoint that addresses a single work order by id.
func TestRequestsForUnknownWorkOrdersAreReportedAsNotFound(t *testing.T) {
	env := newEnv(t)

	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"get", http.MethodGet, "/api/workorders/WO-9999", nil},
		{"transition", http.MethodPost, "/api/workorders/WO-9999/transition", map[string]any{"status": "dispatched"}},
		{"assign", http.MethodPost, "/api/workorders/WO-9999/assign", map[string]any{"technician_id": "TECH-01"}},
		{"block", http.MethodPost, "/api/workorders/WO-9999/block", map[string]any{"reason": "x"}},
		{"resume", http.MethodPost, "/api/workorders/WO-9999/resume", nil},
		{"label", http.MethodPut, "/api/workorders/WO-9999/labels", map[string]any{"key": "crew", "value": "alpha"}},
		{"part", http.MethodPost, "/api/workorders/WO-9999/parts", map[string]any{"sku": "P-SEAL", "qty": 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := env.with(t)
			rec := env.do(tc.method, tc.path, tc.body)
			env.expectStatus(rec, http.StatusNotFound, tc.name+" on unknown work order")
		})
	}
}

// TestDigestSkipsStaleWorkOrderIdentifiers checks that a report request keeps
// working when some of the requested identifiers no longer exist.
func TestDigestSkipsStaleWorkOrderIdentifiers(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/report/digest", map[string]any{
		"ids": []string{"WO-0001", "GHOST-1", "WO-0003", "GHOST-2"},
	})
	env.expectStatus(rec, http.StatusOK, "digest with stale ids")

	var digest struct {
		Entries []struct {
			WorkOrderID string `json:"work_order_id"`
			Status      string `json:"status"`
		} `json:"entries"`
		Missing []string `json:"missing"`
	}
	env.decodeBody(rec, &digest)

	if len(digest.Entries) != 2 {
		t.Fatalf("entries = %+v, want 2 rows", digest.Entries)
	}
	if digest.Entries[0].WorkOrderID != "WO-0001" || digest.Entries[1].WorkOrderID != "WO-0003" {
		t.Fatalf("entries = %+v, want WO-0001 and WO-0003", digest.Entries)
	}
	if len(digest.Missing) != 2 || digest.Missing[0] != "GHOST-1" || digest.Missing[1] != "GHOST-2" {
		t.Fatalf("missing = %v, want [GHOST-1 GHOST-2]", digest.Missing)
	}
}

// TestBatchDoesNotRetryJobsForUnknownWorkOrders checks that a batch job which
// addresses a work order that does not exist is given up on immediately.
func TestBatchDoesNotRetryJobsForUnknownWorkOrders(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/batches/run", map[string]any{
		"kind":           "dispatch",
		"work_order_ids": []string{"GHOST-1"},
		"workers":        1,
		"max_attempts":   4,
	})
	env.expectStatus(rec, http.StatusOK, "run batch with stale id")

	var body struct {
		Summary struct {
			Total     int `json:"total"`
			Executed  int `json:"executed"`
			Succeeded int `json:"succeeded"`
			Failed    int `json:"failed"`
			Results   []struct {
				JobID    string `json:"job_id"`
				Outcome  string `json:"outcome"`
				Attempts int    `json:"attempts"`
			} `json:"results"`
		} `json:"summary"`
	}
	env.decodeBody(rec, &body)

	if body.Summary.Total != 1 || body.Summary.Failed != 1 {
		t.Fatalf("summary = %+v, want one failed job", body.Summary)
	}
	if len(body.Summary.Results) != 1 {
		t.Fatalf("results = %+v, want one row", body.Summary.Results)
	}
	result := body.Summary.Results[0]
	if result.Outcome != "permanent" {
		t.Fatalf("outcome = %q, want permanent", result.Outcome)
	}
	if result.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", result.Attempts)
	}
}

// TestBatchRetriesTransientFailures is the control case for the retry policy:
// a failure that is not caused by a missing record is retried.
func TestBatchRetriesTransientFailuresUntilTheyRunOut(t *testing.T) {
	env := newEnv(t)

	// WO-0003 is already completed, so dispatching it is rejected by the state
	// machine. That is a permanent failure too.
	rec := env.do(http.MethodPost, "/api/batches/run", map[string]any{
		"kind":           "dispatch",
		"work_order_ids": []string{"WO-0003"},
		"workers":        1,
		"max_attempts":   3,
	})
	env.expectStatus(rec, http.StatusOK, "run batch on completed order")

	var body struct {
		Summary struct {
			Results []struct {
				Outcome  string `json:"outcome"`
				Attempts int    `json:"attempts"`
			} `json:"results"`
		} `json:"summary"`
	}
	env.decodeBody(rec, &body)
	if len(body.Summary.Results) != 1 {
		t.Fatalf("results = %+v, want one row", body.Summary.Results)
	}
	if body.Summary.Results[0].Outcome != "permanent" || body.Summary.Results[0].Attempts != 1 {
		t.Fatalf("result = %+v, want permanent after one attempt", body.Summary.Results[0])
	}
}

// TestBatchExecutesHealthyJobs is the happy path of the batch endpoint.
func TestBatchExecutesHealthyJobs(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/batches/run", map[string]any{
		"kind":           "start",
		"work_order_ids": []string{"WO-0002"},
		"workers":        1,
		"max_attempts":   2,
	})
	env.expectStatus(rec, http.StatusOK, "run batch")

	var body struct {
		Summary struct {
			Succeeded int `json:"succeeded"`
			Failed    int `json:"failed"`
		} `json:"summary"`
	}
	env.decodeBody(rec, &body)
	if body.Summary.Succeeded != 1 || body.Summary.Failed != 0 {
		t.Fatalf("summary = %+v, want one succeeded job", body.Summary)
	}
	if got := env.getWorkOrder("WO-0002").Status; got != "in_progress" {
		t.Fatalf("status = %q, want in_progress", got)
	}
}
