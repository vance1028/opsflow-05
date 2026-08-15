package report_test

import (
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/report"
	"opsflow/internal/sla"
	"opsflow/internal/store"
	"opsflow/internal/workorder"
)

var reportNow = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

func newReportEnv(t *testing.T) (*report.Service, *workorder.Service, *store.Store) {
	t.Helper()
	st := store.New()
	if err := st.PutSite(model.Site{ID: "SITE-A", OpenHour: 8, ShutHour: 18, Warehouse: "WH-A"}); err != nil {
		t.Fatalf("put site: %v", err)
	}
	if err := st.PutSite(model.Site{ID: "SITE-B", OpenHour: 9, ShutHour: 17, Warehouse: "WH-B"}); err != nil {
		t.Fatalf("put site: %v", err)
	}
	if err := st.PutTechnician(model.Technician{ID: "TECH-1"}); err != nil {
		t.Fatalf("put technician: %v", err)
	}
	orders := workorder.New(st, func() time.Time { return reportNow })
	return report.New(st, orders, sla.DefaultPolicy()), orders, st
}

func seedOrder(t *testing.T, orders *workorder.Service, site string, priority model.Priority, statuses ...model.Status) string {
	t.Helper()
	wo, err := orders.Create(workorder.CreateRequest{Title: "job", SiteID: site, Priority: priority})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := orders.Schedule(wo.ID, reportNow); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	for _, status := range statuses {
		if _, err := orders.Transition(wo.ID, status, "test"); err != nil {
			t.Fatalf("transition %s -> %s: %v", wo.ID, status, err)
		}
	}
	return wo.ID
}

func TestSummaryGroupsTheFleet(t *testing.T) {
	rep, orders, _ := newReportEnv(t)

	seedOrder(t, orders, "SITE-A", model.PriorityHigh, model.StatusDispatched, model.StatusInProgress)
	seedOrder(t, orders, "SITE-A", model.PriorityNormal)
	completed := seedOrder(t, orders, "SITE-B", model.PriorityCritical,
		model.StatusDispatched, model.StatusInProgress, model.StatusCompleted)
	blocked := seedOrder(t, orders, "SITE-B", model.PriorityLow, model.StatusDispatched)
	if _, err := orders.Block(blocked, "waiting"); err != nil {
		t.Fatalf("block: %v", err)
	}

	summary, err := rep.Build(reportNow)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if summary.TotalOrders != 4 {
		t.Fatalf("total = %d, want 4", summary.TotalOrders)
	}
	if summary.OpenOrders != 3 {
		t.Fatalf("open = %d, want 3", summary.OpenOrders)
	}
	if summary.BlockedOrders != 1 {
		t.Fatalf("blocked = %d, want 1", summary.BlockedOrders)
	}
	if summary.ByStatus["completed"] != 1 || summary.ByStatus["in_progress"] != 1 {
		t.Fatalf("by status = %v", summary.ByStatus)
	}
	if summary.BySite["SITE-A"] != 2 || summary.BySite["SITE-B"] != 2 {
		t.Fatalf("by site = %v", summary.BySite)
	}
	if summary.ByPriority["critical"] != 1 {
		t.Fatalf("by priority = %v", summary.ByPriority)
	}
	if len(summary.SLA) != 4 {
		t.Fatalf("sla rows = %d, want 4", len(summary.SLA))
	}
	if summary.SLA[0].WorkOrderID != "WO-0001" {
		t.Fatalf("sla rows are not sorted: %+v", summary.SLA)
	}
	if completed == "" {
		t.Fatal("completed order id is empty")
	}
}

func TestSummaryFlagsBreachedOrders(t *testing.T) {
	rep, orders, _ := newReportEnv(t)
	seedOrder(t, orders, "SITE-A", model.PriorityCritical, model.StatusDispatched)

	fresh, err := rep.Build(reportNow)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if fresh.BreachedOrders != 0 {
		t.Fatalf("breached right away = %d, want 0", fresh.BreachedOrders)
	}

	late, err := rep.Build(reportNow.Add(9 * time.Hour))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if late.BreachedOrders != 1 {
		t.Fatalf("breached after the window = %d, want 1", late.BreachedOrders)
	}
}

func TestBacklogIsSortedByDeadline(t *testing.T) {
	rep, orders, _ := newReportEnv(t)
	low := seedOrder(t, orders, "SITE-A", model.PriorityLow, model.StatusDispatched)
	critical := seedOrder(t, orders, "SITE-A", model.PriorityCritical, model.StatusDispatched)
	seedOrder(t, orders, "SITE-B", model.PriorityHigh, model.StatusDispatched)

	rows, err := rep.Backlog("SITE-A", reportNow)
	if err != nil {
		t.Fatalf("backlog: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].WorkOrderID != critical || rows[1].WorkOrderID != low {
		t.Fatalf("rows = %+v, want the critical order first", rows)
	}
	if _, err := rep.Backlog("SITE-NOPE", reportNow); err == nil {
		t.Fatal("backlog of an unknown site: want error, got nil")
	}
}

func TestDigestReportsRequestedOrdersAndStaleIdentifiers(t *testing.T) {
	rep, orders, _ := newReportEnv(t)
	first := seedOrder(t, orders, "SITE-A", model.PriorityHigh, model.StatusDispatched)
	second := seedOrder(t, orders, "SITE-B", model.PriorityLow)

	digest, err := rep.Digest([]string{second, "GHOST-2", first, "GHOST-1"})
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	if len(digest.Entries) != 2 {
		t.Fatalf("entries = %+v, want 2", digest.Entries)
	}
	if digest.Entries[0].WorkOrderID != first {
		t.Fatalf("entries are not sorted: %+v", digest.Entries)
	}
	if digest.Entries[0].Status != "dispatched" {
		t.Fatalf("first entry status = %q, want dispatched", digest.Entries[0].Status)
	}
	want := []string{"GHOST-1", "GHOST-2"}
	if len(digest.Missing) != 2 || digest.Missing[0] != want[0] || digest.Missing[1] != want[1] {
		t.Fatalf("missing = %v, want %v", digest.Missing, want)
	}
}

func TestTechnicianLoadCountsOpenOrders(t *testing.T) {
	rep, orders, _ := newReportEnv(t)
	assigned := seedOrder(t, orders, "SITE-A", model.PriorityHigh, model.StatusDispatched)
	if _, err := orders.Assign(assigned, "TECH-1"); err != nil {
		t.Fatalf("assign: %v", err)
	}
	seedOrder(t, orders, "SITE-A", model.PriorityLow)
	done := seedOrder(t, orders, "SITE-B", model.PriorityNormal,
		model.StatusDispatched, model.StatusInProgress, model.StatusCompleted)
	if _, err := orders.Assign(done, "TECH-1"); err == nil {
		t.Fatal("assigning a completed order must fail")
	}

	load := rep.TechnicianLoad()
	if load["TECH-1"] != 1 {
		t.Fatalf("TECH-1 load = %d, want 1", load["TECH-1"])
	}
	if load["unassigned"] != 1 {
		t.Fatalf("unassigned load = %d, want 1", load["unassigned"])
	}
}

func TestSummaryAveragesCompletionTime(t *testing.T) {
	rep, orders, st := newReportEnv(t)
	id := seedOrder(t, orders, "SITE-A", model.PriorityHigh,
		model.StatusDispatched, model.StatusInProgress, model.StatusCompleted)

	if err := st.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		wo.CompletedAt = wo.CreatedAt.Add(2 * time.Hour)
		return nil
	}); err != nil {
		t.Fatalf("update: %v", err)
	}

	summary, err := rep.Build(reportNow)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if summary.AvgCompletionMinutes != 120 {
		t.Fatalf("average completion = %d, want 120", summary.AvgCompletionMinutes)
	}
}
