package api_test

import (
	"net/http"
	"testing"
	"time"
)

func TestHealthEndpointReportsOK(t *testing.T) {
	env := newEnv(t)
	rec := env.do(http.MethodGet, "/healthz", nil)
	env.expectStatus(rec, http.StatusOK, "healthz")

	var body struct {
		Status string `json:"status"`
		Time   string `json:"time"`
	}
	env.decodeBody(rec, &body)
	if body.Status != "ok" {
		t.Fatalf("status = %q, want ok", body.Status)
	}
	if body.Time == "" {
		t.Fatal("time is empty")
	}
}

func TestListWorkOrdersFiltersBySiteAndStatus(t *testing.T) {
	env := newEnv(t)

	all := env.listWorkOrders("/api/workorders")
	if all.Count != 4 {
		t.Fatalf("total work orders = %d, want 4", all.Count)
	}

	north := env.listWorkOrders("/api/workorders?site_id=SITE-NORTH")
	if north.Count != 2 {
		t.Fatalf("SITE-NORTH work orders = %d, want 2", north.Count)
	}

	open := env.listWorkOrders("/api/workorders?open=true")
	if open.Count != 3 {
		t.Fatalf("open work orders = %d, want 3", open.Count)
	}

	completed := env.listWorkOrders("/api/workorders?status=completed")
	if completed.Count != 1 {
		t.Fatalf("completed work orders = %d, want 1", completed.Count)
	}
	if completed.Items[0].ID != "WO-0003" {
		t.Fatalf("completed work order = %q, want WO-0003", completed.Items[0].ID)
	}

	rec := env.do(http.MethodGet, "/api/workorders?status=nonsense", nil)
	env.expectStatus(rec, http.StatusBadRequest, "unknown status filter")
}

func TestCreateWorkOrderStartsAsDraft(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/workorders", map[string]any{
		"title":    "belt tension check",
		"site_id":  "SITE-SOUTH",
		"asset_id": "AST-2001",
		"priority": "high",
		"labels":   map[string]string{"crew": "bravo"},
		"parts":    []map[string]any{{"sku": "P-BELT", "qty": 1}},
	})
	env.expectStatus(rec, http.StatusCreated, "create work order")

	var created workOrderBody
	env.decodeBody(rec, &created)
	if created.Status != "draft" {
		t.Fatalf("status = %q, want draft", created.Status)
	}
	if created.Priority != "high" {
		t.Fatalf("priority = %q, want high", created.Priority)
	}
	if created.Labels["crew"] != "bravo" {
		t.Fatalf("labels = %v, want crew=bravo", created.Labels)
	}

	fetched := env.getWorkOrder(created.ID)
	if fetched.Title != "belt tension check" {
		t.Fatalf("title = %q, want %q", fetched.Title, "belt tension check")
	}
}

func TestCreateWorkOrderRejectsInvalidPayload(t *testing.T) {
	env := newEnv(t)

	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"missing title", map[string]any{"site_id": "SITE-NORTH"}, http.StatusBadRequest},
		{"missing site", map[string]any{"title": "x"}, http.StatusBadRequest},
		{"unknown priority", map[string]any{"title": "x", "site_id": "SITE-NORTH", "priority": "urgent"}, http.StatusBadRequest},
		{"bad schedule", map[string]any{"title": "x", "site_id": "SITE-NORTH", "scheduled_at": "tomorrow"}, http.StatusBadRequest},
		{"unknown site", map[string]any{"title": "x", "site_id": "SITE-NOPE"}, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := env.with(t)
			rec := env.do(http.MethodPost, "/api/workorders", tc.body)
			env.expectStatus(rec, tc.want, tc.name)
		})
	}
}

func TestWorkOrderLifecycleFollowsStateMachine(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/workorders", map[string]any{
		"title":   "gearbox oil change",
		"site_id": "SITE-NORTH",
	})
	env.expectStatus(rec, http.StatusCreated, "create work order")
	var wo workOrderBody
	env.decodeBody(rec, &wo)

	// A draft order cannot jump straight to in_progress.
	rec = env.do(http.MethodPost, "/api/workorders/"+wo.ID+"/transition", map[string]any{"status": "in_progress"})
	env.expectStatus(rec, http.StatusConflict, "draft to in_progress")

	rec = env.do(http.MethodPost, "/api/workorders/"+wo.ID+"/schedule", map[string]any{
		"scheduled_at": baseTime.Add(3 * time.Hour).Format(time.RFC3339),
	})
	env.expectStatus(rec, http.StatusOK, "schedule")

	rec = env.do(http.MethodPost, "/api/workorders/"+wo.ID+"/assign", map[string]any{"technician_id": "TECH-01"})
	env.expectStatus(rec, http.StatusOK, "assign")

	for _, status := range []string{"dispatched", "in_progress", "completed"} {
		rec = env.do(http.MethodPost, "/api/workorders/"+wo.ID+"/transition", map[string]any{"status": status})
		env.expectStatus(rec, http.StatusOK, "transition to "+status)
	}

	final := env.getWorkOrder(wo.ID)
	if final.Status != "completed" {
		t.Fatalf("status = %q, want completed", final.Status)
	}
	if final.Technician != "TECH-01" {
		t.Fatalf("technician = %q, want TECH-01", final.Technician)
	}

	// Completed is terminal.
	rec = env.do(http.MethodPost, "/api/workorders/"+wo.ID+"/transition", map[string]any{"status": "in_progress"})
	env.expectStatus(rec, http.StatusConflict, "reopen completed order")
	rec = env.do(http.MethodPost, "/api/workorders/"+wo.ID+"/transition", map[string]any{"status": "cancelled"})
	env.expectStatus(rec, http.StatusConflict, "cancel completed order")
}

func TestTransitionRejectsUnknownStatusAndBlockShortcut(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/workorders/WO-0001/transition", map[string]any{"status": "sleeping"})
	env.expectStatus(rec, http.StatusBadRequest, "unknown status")

	rec = env.do(http.MethodPost, "/api/workorders/WO-0001/transition", map[string]any{"status": "blocked"})
	env.expectStatus(rec, http.StatusBadRequest, "blocked via transition endpoint")
}

func TestAddPartAndInventoryEndpoints(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodPost, "/api/workorders/WO-0002/parts", map[string]any{"sku": "P-FILTER", "qty": 3})
	env.expectStatus(rec, http.StatusOK, "add part")

	rec = env.do(http.MethodPost, "/api/workorders/WO-0002/parts", map[string]any{"sku": "P-FILTER", "qty": 0})
	env.expectStatus(rec, http.StatusBadRequest, "add part with zero qty")

	rec = env.do(http.MethodGet, "/api/inventory/WH-NORTH", nil)
	env.expectStatus(rec, http.StatusOK, "stock")
	var stock struct {
		Count int `json:"count"`
		Items []struct {
			SKU    string `json:"sku"`
			OnHand int    `json:"on_hand"`
		} `json:"items"`
	}
	env.decodeBody(rec, &stock)
	if stock.Count != 4 {
		t.Fatalf("WH-NORTH stock rows = %d, want 4", stock.Count)
	}
}

func TestReportSummaryCountsFleetState(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodGet, "/api/report/summary", nil)
	env.expectStatus(rec, http.StatusOK, "summary")

	var summary struct {
		TotalOrders   int            `json:"total_orders"`
		OpenOrders    int            `json:"open_orders"`
		BlockedOrders int            `json:"blocked_orders"`
		ByStatus      map[string]int `json:"by_status"`
		BySite        map[string]int `json:"by_site"`
	}
	env.decodeBody(rec, &summary)
	if summary.TotalOrders != 4 {
		t.Fatalf("total_orders = %d, want 4", summary.TotalOrders)
	}
	if summary.OpenOrders != 3 {
		t.Fatalf("open_orders = %d, want 3", summary.OpenOrders)
	}
	if summary.BlockedOrders != 0 {
		t.Fatalf("blocked_orders = %d, want 0", summary.BlockedOrders)
	}
	if summary.ByStatus["completed"] != 1 {
		t.Fatalf("by_status[completed] = %d, want 1", summary.ByStatus["completed"])
	}
	if summary.BySite["SITE-NORTH"] != 2 {
		t.Fatalf("by_site[SITE-NORTH] = %d, want 2", summary.BySite["SITE-NORTH"])
	}
}

func TestSiteBacklogOrdersByDeadline(t *testing.T) {
	env := newEnv(t)

	rec := env.do(http.MethodGet, "/api/sites/SITE-NORTH/backlog", nil)
	env.expectStatus(rec, http.StatusOK, "backlog")

	var backlog struct {
		Count int `json:"count"`
		Items []struct {
			WorkOrderID string `json:"work_order_id"`
			Health      string `json:"health"`
		} `json:"items"`
	}
	env.decodeBody(rec, &backlog)
	if backlog.Count != 2 {
		t.Fatalf("backlog rows = %d, want 2", backlog.Count)
	}
	if backlog.Items[0].WorkOrderID != "WO-0001" {
		t.Fatalf("first backlog row = %q, want WO-0001", backlog.Items[0].WorkOrderID)
	}

	rec = env.do(http.MethodGet, "/api/sites/SITE-NOPE/backlog", nil)
	env.expectStatus(rec, http.StatusNotFound, "backlog of unknown site")
}

func TestListSitesReturnsReferenceData(t *testing.T) {
	env := newEnv(t)
	rec := env.do(http.MethodGet, "/api/sites", nil)
	env.expectStatus(rec, http.StatusOK, "sites")

	var sites struct {
		Count int `json:"count"`
		Items []struct {
			ID        string `json:"id"`
			Warehouse string `json:"warehouse"`
		} `json:"items"`
	}
	env.decodeBody(rec, &sites)
	if sites.Count != 3 {
		t.Fatalf("sites = %d, want 3", sites.Count)
	}
	if sites.Items[0].ID != "SITE-EAST" {
		t.Fatalf("first site = %q, want SITE-EAST", sites.Items[0].ID)
	}
}

// listWorkOrdersBody is the decoded shape of the work order listing.
type listWorkOrdersBody struct {
	Count int             `json:"count"`
	Items []workOrderBody `json:"items"`
}

func (e *env) listWorkOrders(path string) listWorkOrdersBody {
	e.t.Helper()
	rec := e.do(http.MethodGet, path, nil)
	e.expectStatus(rec, http.StatusOK, "list "+path)
	var body listWorkOrdersBody
	e.decodeBody(rec, &body)
	return body
}
