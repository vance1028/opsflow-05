package inventory_test

import (
	"reflect"
	"testing"
	"time"

	"opsflow/internal/inventory"
	"opsflow/internal/model"
	"opsflow/internal/store"
)

var pickBase = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

// newRouteStore builds a store with one site and the given work orders.
func newRouteStore(t *testing.T, orders map[string][]model.PartLine) *store.Store {
	t.Helper()
	st := store.New()
	if err := st.PutSite(model.Site{
		ID: "SITE-A", Name: "site a", Region: "north",
		OpenHour: 8, ShutHour: 18, Warehouse: "WH-A",
	}); err != nil {
		t.Fatalf("put site: %v", err)
	}
	for id, parts := range orders {
		wo := model.NewWorkOrder(id, "job "+id, "SITE-A", "", model.PriorityNormal, pickBase)
		wo.Parts = parts
		if err := st.PutWorkOrder(wo); err != nil {
			t.Fatalf("put work order %s: %v", id, err)
		}
	}
	return st
}

// TestRoutePickListsAreIndependent checks the pick lists of one route: every
// list carries the shared staging lines of the route plus exactly the parts of
// its own work order, and no list is affected by the other lists.
func TestRoutePickListsAreIndependent(t *testing.T) {
	st := newRouteStore(t, map[string][]model.PartLine{
		"WO-A": {{SKU: "P-AAA", Qty: 2}},
		"WO-B": {{SKU: "P-BBB", Qty: 1}, {SKU: "P-CCC", Qty: 4}},
		"WO-C": {{SKU: "P-DDD", Qty: 3}},
	})
	svc := inventory.New(st)

	route := inventory.Route{
		ID:        "R-1",
		Warehouse: "WH-A",
		Staging: []model.PartLine{
			{SKU: "P-GLOVES", Qty: 2},
			{SKU: "P-TAPE", Qty: 1},
		},
	}

	lists, err := svc.PlanRoute(route, []string{"WO-A", "WO-B", "WO-C"})
	if err != nil {
		t.Fatalf("plan route: %v", err)
	}
	if len(lists) != 3 {
		t.Fatalf("pick lists = %d, want 3", len(lists))
	}

	want := map[string][]model.PartLine{
		"WO-A": {
			{SKU: "P-GLOVES", Qty: 2},
			{SKU: "P-TAPE", Qty: 1},
			{SKU: "P-AAA", Qty: 2},
		},
		"WO-B": {
			{SKU: "P-GLOVES", Qty: 2},
			{SKU: "P-TAPE", Qty: 1},
			{SKU: "P-BBB", Qty: 1},
			{SKU: "P-CCC", Qty: 4},
		},
		"WO-C": {
			{SKU: "P-GLOVES", Qty: 2},
			{SKU: "P-TAPE", Qty: 1},
			{SKU: "P-DDD", Qty: 3},
		},
	}
	wantQty := map[string]int{"WO-A": 5, "WO-B": 8, "WO-C": 6}

	for _, list := range lists {
		expected, ok := want[list.WorkOrderID]
		if !ok {
			t.Fatalf("unexpected pick list for %q", list.WorkOrderID)
		}
		if !reflect.DeepEqual(list.Lines, expected) {
			t.Errorf("pick list %s lines = %+v, want %+v", list.WorkOrderID, list.Lines, expected)
		}
		if got := list.TotalQty(); got != wantQty[list.WorkOrderID] {
			t.Errorf("pick list %s total qty = %d, want %d", list.WorkOrderID, got, wantQty[list.WorkOrderID])
		}
		if list.RouteID != "R-1" || list.Warehouse != "WH-A" {
			t.Errorf("pick list %s route = %q/%q, want R-1/WH-A", list.WorkOrderID, list.RouteID, list.Warehouse)
		}
	}
}

// TestRoutePickListsWithSingleOrder covers the smallest route.
func TestRoutePickListsWithSingleOrder(t *testing.T) {
	st := newRouteStore(t, map[string][]model.PartLine{
		"WO-A": {{SKU: "P-AAA", Qty: 2}, {SKU: "P-AAA", Qty: 3}},
	})
	svc := inventory.New(st)

	lists, err := svc.PlanRoute(inventory.Route{
		ID:        "R-2",
		Warehouse: "WH-A",
		Staging:   []model.PartLine{{SKU: "P-GLOVES", Qty: 1}},
	}, []string{"WO-A"})
	if err != nil {
		t.Fatalf("plan route: %v", err)
	}

	want := []model.PartLine{{SKU: "P-GLOVES", Qty: 1}, {SKU: "P-AAA", Qty: 5}}
	if !reflect.DeepEqual(lists[0].Lines, want) {
		t.Fatalf("lines = %+v, want %+v", lists[0].Lines, want)
	}
}

// TestRoutePickListsWithoutStagingLines checks routes that carry no shared
// consumables.
func TestRoutePickListsWithoutStagingLines(t *testing.T) {
	st := newRouteStore(t, map[string][]model.PartLine{
		"WO-A": {{SKU: "P-AAA", Qty: 1}},
		"WO-B": {{SKU: "P-BBB", Qty: 2}, {SKU: "P-CCC", Qty: 1}},
	})
	svc := inventory.New(st)

	lists, err := svc.PlanRoute(inventory.Route{ID: "R-3", Warehouse: "WH-A"}, []string{"WO-A", "WO-B"})
	if err != nil {
		t.Fatalf("plan route: %v", err)
	}

	want := map[string][]model.PartLine{
		"WO-A": {{SKU: "P-AAA", Qty: 1}},
		"WO-B": {{SKU: "P-BBB", Qty: 2}, {SKU: "P-CCC", Qty: 1}},
	}
	for _, list := range lists {
		if !reflect.DeepEqual(list.Lines, want[list.WorkOrderID]) {
			t.Errorf("pick list %s lines = %+v, want %+v", list.WorkOrderID, list.Lines, want[list.WorkOrderID])
		}
	}
}

// TestRoutePickListsMutationDoesNotLeak checks that editing one returned pick
// list never changes another one.
func TestRoutePickListsMutationDoesNotLeak(t *testing.T) {
	st := newRouteStore(t, map[string][]model.PartLine{
		"WO-A": {{SKU: "P-AAA", Qty: 1}},
		"WO-B": {{SKU: "P-BBB", Qty: 1}},
	})
	svc := inventory.New(st)

	lists, err := svc.PlanRoute(inventory.Route{
		ID:        "R-4",
		Warehouse: "WH-A",
		Staging:   []model.PartLine{{SKU: "P-GLOVES", Qty: 2}},
	}, []string{"WO-A", "WO-B"})
	if err != nil {
		t.Fatalf("plan route: %v", err)
	}

	lists[0].Lines[0].Qty = 99
	if lists[1].Lines[0].Qty != 2 {
		t.Fatalf("second pick list staging qty = %d, want 2", lists[1].Lines[0].Qty)
	}
}

// TestPlanRouteRejectsUnknownWorkOrder covers the failure path.
func TestPlanRouteRejectsUnknownWorkOrder(t *testing.T) {
	st := newRouteStore(t, map[string][]model.PartLine{"WO-A": {{SKU: "P-AAA", Qty: 1}}})
	svc := inventory.New(st)

	if _, err := svc.PlanRoute(inventory.Route{ID: "R-5", Warehouse: "WH-A"}, []string{"WO-A", "WO-ZZ"}); err == nil {
		t.Fatal("plan route with unknown work order: want error, got nil")
	}
	if _, err := svc.PlanRoute(inventory.Route{ID: "R-5"}, []string{"WO-A"}); err == nil {
		t.Fatal("plan route without warehouse: want error, got nil")
	}
}
