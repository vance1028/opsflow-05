package dispatch_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"opsflow/internal/dispatch"
	"opsflow/internal/errs"
	"opsflow/internal/inventory"
	"opsflow/internal/model"
	"opsflow/internal/runner"
	"opsflow/internal/store"
	"opsflow/internal/workorder"
)

var dispatchNow = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

func newDispatchEnv(t *testing.T) (*dispatch.Handler, *workorder.Service) {
	t.Helper()
	st := store.New()
	if err := st.PutSite(model.Site{ID: "SITE-A", OpenHour: 8, ShutHour: 18, Warehouse: "WH-A"}); err != nil {
		t.Fatalf("put site: %v", err)
	}
	if err := st.PutPart(model.Part{SKU: "P-AAA", Warehouse: "WH-A", OnHand: 10}); err != nil {
		t.Fatalf("put part: %v", err)
	}
	orders := workorder.New(st, func() time.Time { return dispatchNow })
	return dispatch.New(orders, inventory.New(st)), orders
}

func newScheduledOrder(t *testing.T, orders *workorder.Service) string {
	t.Helper()
	wo, err := orders.Create(workorder.CreateRequest{
		Title:  "job",
		SiteID: "SITE-A",
		Parts:  []model.PartLine{{SKU: "P-AAA", Qty: 2}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := orders.Schedule(wo.ID, dispatchNow); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	return wo.ID
}

func TestPlanJobsSortsAndNumbers(t *testing.T) {
	jobs := dispatch.PlanJobs(dispatch.KindDispatch, []string{"WO-3", "WO-1", "WO-2"})
	if len(jobs) != 3 {
		t.Fatalf("jobs = %d, want 3", len(jobs))
	}
	want := []struct{ id, workOrder string }{
		{"dispatch-001", "WO-1"},
		{"dispatch-002", "WO-2"},
		{"dispatch-003", "WO-3"},
	}
	for i, expected := range want {
		if jobs[i].ID != expected.id || jobs[i].WorkOrderID != expected.workOrder {
			t.Fatalf("job %d = %+v, want %+v", i, jobs[i], expected)
		}
		if jobs[i].Kind != dispatch.KindDispatch {
			t.Fatalf("job %d kind = %q, want dispatch", i, jobs[i].Kind)
		}
	}
	if len(dispatch.PlanJobs(dispatch.KindStart, nil)) != 0 {
		t.Fatal("planning without identifiers must produce no jobs")
	}
	if len(dispatch.KnownKinds()) != 5 {
		t.Fatalf("known kinds = %v, want 5", dispatch.KnownKinds())
	}
}

func TestPlanBatchUsesTheDispatchQueue(t *testing.T) {
	handler, orders := newDispatchEnv(t)
	if handler == nil {
		t.Fatal("handler is nil")
	}
	newScheduledOrder(t, orders)
	newScheduledOrder(t, orders)

	jobs := dispatch.PlanBatch(orders, "SITE-A", dispatch.KindDispatch)
	if len(jobs) != 2 {
		t.Fatalf("jobs = %d, want 2", len(jobs))
	}
	if len(dispatch.PlanBatch(orders, "SITE-NOPE", dispatch.KindDispatch)) != 0 {
		t.Fatal("an unknown site must produce no jobs")
	}
}

func TestExecuteWalksTheLifecycle(t *testing.T) {
	handler, orders := newDispatchEnv(t)
	id := newScheduledOrder(t, orders)

	steps := []struct {
		kind string
		want model.Status
	}{
		{dispatch.KindReserveParts, model.StatusScheduled},
		{dispatch.KindDispatch, model.StatusDispatched},
		{dispatch.KindStart, model.StatusInProgress},
		{dispatch.KindComplete, model.StatusCompleted},
	}
	for _, step := range steps {
		job := runner.Job{ID: step.kind + "-1", WorkOrderID: id, Kind: step.kind}
		if err := handler.Execute(context.Background(), job); err != nil {
			t.Fatalf("execute %s: %v", step.kind, err)
		}
		wo, err := orders.Get(id)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if wo.Status != step.want {
			t.Fatalf("status after %s = %q, want %q", step.kind, wo.Status, step.want)
		}
	}
}

func TestExecuteResumesBlockedOrders(t *testing.T) {
	handler, orders := newDispatchEnv(t)
	id := newScheduledOrder(t, orders)

	for _, status := range []model.Status{model.StatusDispatched, model.StatusInProgress} {
		if _, err := orders.Transition(id, status, "test"); err != nil {
			t.Fatalf("transition: %v", err)
		}
	}
	if _, err := orders.Block(id, "waiting"); err != nil {
		t.Fatalf("block: %v", err)
	}

	job := runner.Job{ID: "resume-1", WorkOrderID: id, Kind: dispatch.KindResume}
	if err := handler.Execute(context.Background(), job); err != nil {
		t.Fatalf("execute resume: %v", err)
	}
	wo, err := orders.Get(id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wo.Status != model.StatusInProgress {
		t.Fatalf("status after resume = %q, want in_progress", wo.Status)
	}
}

func TestExecuteRejectsUnknownKindAndMissingOrder(t *testing.T) {
	handler, orders := newDispatchEnv(t)
	id := newScheduledOrder(t, orders)

	err := handler.Execute(context.Background(), runner.Job{ID: "x-1", WorkOrderID: id, Kind: "teleport"})
	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("unknown kind: err = %v, want invalid", err)
	}

	err = handler.Execute(context.Background(), runner.Job{ID: "x-2", WorkOrderID: "WO-9999", Kind: dispatch.KindDispatch})
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("unknown work order: err = %v, want not found", err)
	}
	if !errs.Permanent(err) {
		t.Fatal("a job for a work order that does not exist must be a permanent failure")
	}
}

func TestExecuteStopsOnACancelledContext(t *testing.T) {
	handler, orders := newDispatchEnv(t)
	id := newScheduledOrder(t, orders)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := handler.Execute(ctx, runner.Job{ID: "x-1", WorkOrderID: id, Kind: dispatch.KindDispatch})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	wo, getErr := orders.Get(id)
	if getErr != nil {
		t.Fatalf("get: %v", getErr)
	}
	if wo.Status != model.StatusScheduled {
		t.Fatalf("status = %q, want the untouched scheduled status", wo.Status)
	}
}

func TestExecuteReportsStockShortages(t *testing.T) {
	handler, orders := newDispatchEnv(t)
	id := newScheduledOrder(t, orders)

	if _, err := orders.AddPart(id, model.PartLine{SKU: "P-AAA", Qty: 50}); err != nil {
		t.Fatalf("add part: %v", err)
	}
	err := handler.Execute(context.Background(), runner.Job{ID: "r-1", WorkOrderID: id, Kind: dispatch.KindReserveParts})
	if !errors.Is(err, errs.ErrInsufficientStock) {
		t.Fatalf("err = %v, want insufficient stock", err)
	}
	if errs.Permanent(err) {
		t.Fatal("a stock shortage must stay retryable")
	}
}
