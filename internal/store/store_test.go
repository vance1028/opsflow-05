package store_test

import (
	"errors"
	"testing"
	"time"

	"opsflow/internal/errs"
	"opsflow/internal/model"
	"opsflow/internal/store"
)

var created = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

func newOrder(id, site string, status model.Status, priority model.Priority) *model.WorkOrder {
	wo := model.NewWorkOrder(id, "job "+id, site, "", priority, created)
	wo.Status = status
	return wo
}

func TestWorkOrderIDsAreSequential(t *testing.T) {
	st := store.New()
	want := []string{"WO-0001", "WO-0002", "WO-0003"}
	for _, id := range want {
		if got := st.NextWorkOrderID(); got != id {
			t.Fatalf("next id = %q, want %q", got, id)
		}
	}
}

func TestCreateWorkOrderRejectsDuplicates(t *testing.T) {
	st := store.New()
	if err := st.CreateWorkOrder(newOrder("WO-1", "SITE-A", model.StatusDraft, model.PriorityNormal)); err != nil {
		t.Fatalf("create: %v", err)
	}
	err := st.CreateWorkOrder(newOrder("WO-1", "SITE-A", model.StatusDraft, model.PriorityNormal))
	if !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("duplicate create: err = %v, want conflict", err)
	}
	if err := st.CreateWorkOrder(nil); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("nil create: err = %v, want invalid", err)
	}
}

func TestWorkOrderReadsAreIsolatedFromTheStore(t *testing.T) {
	st := store.New()
	order := newOrder("WO-1", "SITE-A", model.StatusDraft, model.PriorityNormal)
	order.Labels["crew"] = "alpha"
	order.Parts = []model.PartLine{{SKU: "P-AAA", Qty: 1}}
	if err := st.PutWorkOrder(order); err != nil {
		t.Fatalf("put: %v", err)
	}

	first, err := st.WorkOrder("WO-1")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	first.Labels["crew"] = "tampered"
	first.Parts[0].Qty = 99
	first.Status = model.StatusCancelled

	second, err := st.WorkOrder("WO-1")
	if err != nil {
		t.Fatalf("read again: %v", err)
	}
	if second.Labels["crew"] != "alpha" {
		t.Fatalf("labels = %v, want crew=alpha", second.Labels)
	}
	if second.Parts[0].Qty != 1 {
		t.Fatalf("part qty = %d, want 1", second.Parts[0].Qty)
	}
	if second.Status != model.StatusDraft {
		t.Fatalf("status = %q, want draft", second.Status)
	}
}

func TestUpdateWorkOrderAppliesTheMutation(t *testing.T) {
	st := store.New()
	if err := st.PutWorkOrder(newOrder("WO-1", "SITE-A", model.StatusDraft, model.PriorityNormal)); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := st.UpdateWorkOrder("WO-1", func(wo *model.WorkOrder) error {
		wo.Status = model.StatusScheduled
		return nil
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := st.WorkOrder("WO-1")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Status != model.StatusScheduled {
		t.Fatalf("status = %q, want scheduled", got.Status)
	}

	if err := st.UpdateWorkOrder("WO-NOPE", func(*model.WorkOrder) error { return nil }); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("update unknown: err = %v, want not found", err)
	}

	sentinel := errors.New("mutator failed")
	if err := st.UpdateWorkOrder("WO-1", func(*model.WorkOrder) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("mutator error = %v, want the mutator failure", err)
	}
}

func TestListAndCountWorkOrdersHonourFilters(t *testing.T) {
	st := store.New()
	orders := []*model.WorkOrder{
		newOrder("WO-3", "SITE-A", model.StatusCompleted, model.PriorityHigh),
		newOrder("WO-1", "SITE-A", model.StatusDraft, model.PriorityNormal),
		newOrder("WO-2", "SITE-B", model.StatusBlocked, model.PriorityHigh),
	}
	for _, wo := range orders {
		if err := st.PutWorkOrder(wo); err != nil {
			t.Fatalf("put %s: %v", wo.ID, err)
		}
	}

	all := st.ListWorkOrders(store.WorkOrderFilter{})
	if len(all) != 3 || all[0].ID != "WO-1" || all[2].ID != "WO-3" {
		t.Fatalf("listing is not sorted by id: %v", ids(all))
	}
	if got := st.CountWorkOrders(store.WorkOrderFilter{SiteID: "SITE-A"}); got != 2 {
		t.Fatalf("SITE-A count = %d, want 2", got)
	}
	if got := st.CountWorkOrders(store.WorkOrderFilter{OpenOnly: true}); got != 2 {
		t.Fatalf("open count = %d, want 2", got)
	}
	if got := st.CountWorkOrders(store.WorkOrderFilter{Priority: model.PriorityHigh}); got != 2 {
		t.Fatalf("high priority count = %d, want 2", got)
	}
	if got := st.CountWorkOrders(store.WorkOrderFilter{Status: model.StatusBlocked}); got != 1 {
		t.Fatalf("blocked count = %d, want 1", got)
	}
}

func TestDeleteWorkOrder(t *testing.T) {
	st := store.New()
	if err := st.PutWorkOrder(newOrder("WO-1", "SITE-A", model.StatusDraft, model.PriorityNormal)); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := st.DeleteWorkOrder("WO-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.WorkOrder("WO-1"); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("read after delete: err = %v, want not found", err)
	}
	if err := st.DeleteWorkOrder("WO-1"); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("delete twice: err = %v, want not found", err)
	}
}

func TestReferenceDataRoundTrip(t *testing.T) {
	st := store.New()

	if err := st.PutSite(model.Site{ID: "SITE-A", Name: "a", OpenHour: 8, ShutHour: 18, Warehouse: "WH-A"}); err != nil {
		t.Fatalf("put site: %v", err)
	}
	if _, err := st.Site("SITE-NOPE"); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("unknown site: err = %v, want not found", err)
	}
	if err := st.PutSite(model.Site{}); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("site without id: err = %v, want invalid", err)
	}

	if err := st.PutAsset(model.Asset{ID: "AST-1", SiteID: "SITE-A"}); err != nil {
		t.Fatalf("put asset: %v", err)
	}
	if _, err := st.Asset("AST-1"); err != nil {
		t.Fatalf("asset: %v", err)
	}

	if err := st.PutTechnician(model.Technician{ID: "TECH-1", Skills: []string{"hvac"}}); err != nil {
		t.Fatalf("put technician: %v", err)
	}
	tech, err := st.Technician("TECH-1")
	if err != nil {
		t.Fatalf("technician: %v", err)
	}
	if !tech.HasSkill("hvac") || tech.HasSkill("rigging") {
		t.Fatalf("skills = %v, want only hvac", tech.Skills)
	}

	if err := st.PutHoliday(model.Holiday{Date: "2026-01-01", Name: "new year"}); err != nil {
		t.Fatalf("put holiday: %v", err)
	}
	if len(st.ListHolidays()) != 1 {
		t.Fatalf("holidays = %d, want 1", len(st.ListHolidays()))
	}
	if _, err := st.Holiday("2026-01-02"); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("unknown holiday: err = %v, want not found", err)
	}
}

func TestPartsArePerWarehouse(t *testing.T) {
	st := store.New()
	for _, part := range []model.Part{
		{SKU: "P-AAA", Warehouse: "WH-A", OnHand: 5},
		{SKU: "P-AAA", Warehouse: "WH-B", OnHand: 9},
	} {
		if err := st.PutPart(part); err != nil {
			t.Fatalf("put part: %v", err)
		}
	}

	a, err := st.Part("WH-A", "P-AAA")
	if err != nil {
		t.Fatalf("part: %v", err)
	}
	if a.OnHand != 5 {
		t.Fatalf("WH-A on hand = %d, want 5", a.OnHand)
	}
	if len(st.ListParts("")) != 2 {
		t.Fatalf("all parts = %d, want 2", len(st.ListParts("")))
	}
	if len(st.ListParts("WH-B")) != 1 {
		t.Fatalf("WH-B parts = %d, want 1", len(st.ListParts("WH-B")))
	}
	if err := st.UpdatePart("WH-A", "P-NOPE", func(*model.Part) error { return nil }); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("update unknown part: err = %v, want not found", err)
	}
}

func ids(orders []*model.WorkOrder) []string {
	out := make([]string, 0, len(orders))
	for _, wo := range orders {
		out = append(out, wo.ID)
	}
	return out
}
