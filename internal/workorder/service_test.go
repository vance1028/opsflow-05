package workorder_test

import (
	"errors"
	"testing"
	"time"

	"opsflow/internal/errs"
	"opsflow/internal/model"
	"opsflow/internal/store"
	"opsflow/internal/workorder"
)

var start = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

func newService(t *testing.T) (*workorder.Service, *store.Store) {
	t.Helper()
	st := store.New()
	if err := st.PutSite(model.Site{ID: "SITE-A", OpenHour: 8, ShutHour: 18, Warehouse: "WH-A"}); err != nil {
		t.Fatalf("put site: %v", err)
	}
	if err := st.PutAsset(model.Asset{ID: "AST-1", SiteID: "SITE-A"}); err != nil {
		t.Fatalf("put asset: %v", err)
	}
	if err := st.PutTechnician(model.Technician{ID: "TECH-1", Region: "north"}); err != nil {
		t.Fatalf("put technician: %v", err)
	}
	return workorder.New(st, func() time.Time { return start }), st
}

func TestTransitionTableAllowsOnlyTheDocumentedMoves(t *testing.T) {
	allowed := map[model.Status][]model.Status{
		model.StatusDraft:      {model.StatusScheduled, model.StatusCancelled},
		model.StatusScheduled:  {model.StatusDispatched, model.StatusCancelled},
		model.StatusDispatched: {model.StatusInProgress, model.StatusBlocked, model.StatusCancelled},
		model.StatusInProgress: {model.StatusBlocked, model.StatusCompleted},
		model.StatusBlocked:    {model.StatusInProgress, model.StatusDispatched, model.StatusCancelled},
		model.StatusCompleted:  {},
		model.StatusCancelled:  {},
	}
	for from, targets := range allowed {
		want := map[model.Status]bool{}
		for _, to := range targets {
			want[to] = true
		}
		for _, to := range model.KnownStatuses() {
			if got := workorder.CanTransition(from, to); got != want[to] {
				t.Errorf("CanTransition(%s, %s) = %t, want %t", from, to, got, want[to])
			}
		}
		if len(workorder.NextStatuses(from)) != len(targets) {
			t.Errorf("NextStatuses(%s) = %v, want %v", from, workorder.NextStatuses(from), targets)
		}
	}
}

func TestCreateAssignsSequentialIdentifiersAndDefaults(t *testing.T) {
	svc, _ := newService(t)

	first, err := svc.Create(workorder.CreateRequest{Title: "  first job  ", SiteID: "SITE-A"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if first.ID != "WO-0001" {
		t.Fatalf("id = %q, want WO-0001", first.ID)
	}
	if first.Title != "first job" {
		t.Fatalf("title = %q, want the trimmed title", first.Title)
	}
	if first.Priority != model.PriorityNormal {
		t.Fatalf("priority = %q, want normal", first.Priority)
	}
	if first.Status != model.StatusDraft {
		t.Fatalf("status = %q, want draft", first.Status)
	}

	second, err := svc.Create(workorder.CreateRequest{
		Title:       "second job",
		SiteID:      "SITE-A",
		AssetID:     "AST-1",
		Priority:    model.PriorityHigh,
		ScheduledAt: start.Add(time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if second.ID != "WO-0002" {
		t.Fatalf("id = %q, want WO-0002", second.ID)
	}
	if !second.ScheduledAt.Equal(start.Add(time.Hour)) {
		t.Fatalf("scheduled at = %s, want %s", second.ScheduledAt, start.Add(time.Hour))
	}
}

func TestGetUnknownWorkOrderIsClassifiedAsNotFound(t *testing.T) {
	svc, _ := newService(t)

	_, err := svc.Get("WO-9999")
	if err == nil {
		t.Fatal("get unknown work order: want error, got nil")
	}
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("err = %v, want a not found error", err)
	}
	if got := err.Error(); got == "" {
		t.Fatal("error message is empty")
	}
}

func TestMutationsOnUnknownWorkOrdersAreClassifiedAsNotFound(t *testing.T) {
	svc, _ := newService(t)

	operations := map[string]func() error{
		"transition": func() error { _, err := svc.Transition("WO-9999", model.StatusScheduled, ""); return err },
		"schedule":   func() error { _, err := svc.Schedule("WO-9999", start); return err },
		"assign":     func() error { _, err := svc.Assign("WO-9999", "TECH-1"); return err },
		"block":      func() error { _, err := svc.Block("WO-9999", "x"); return err },
		"resume":     func() error { _, err := svc.Resume("WO-9999"); return err },
		"label":      func() error { _, err := svc.SetLabel("WO-9999", "k", "v"); return err },
		"part":       func() error { _, err := svc.AddPart("WO-9999", model.PartLine{SKU: "P-AAA", Qty: 1}); return err },
	}
	for name, op := range operations {
		t.Run(name, func(t *testing.T) {
			if err := op(); !errors.Is(err, errs.ErrNotFound) {
				t.Fatalf("err = %v, want a not found error", err)
			}
		})
	}
}

func TestIllegalTransitionsAreClassifiedSeparately(t *testing.T) {
	svc, _ := newService(t)
	wo, err := svc.Create(workorder.CreateRequest{Title: "job", SiteID: "SITE-A"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	_, err = svc.Transition(wo.ID, model.StatusCompleted, "")
	if !errors.Is(err, errs.ErrIllegalTransition) {
		t.Fatalf("err = %v, want an illegal transition error", err)
	}
	if errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("err = %v, must not be classified as not found", err)
	}
	if !errs.Permanent(err) {
		t.Fatal("an illegal transition must be a permanent failure")
	}
}

func TestScheduleMovesDraftToScheduled(t *testing.T) {
	svc, _ := newService(t)
	wo, err := svc.Create(workorder.CreateRequest{Title: "job", SiteID: "SITE-A"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	scheduled, err := svc.Schedule(wo.ID, start.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("schedule: %v", err)
	}
	if scheduled.Status != model.StatusScheduled {
		t.Fatalf("status = %q, want scheduled", scheduled.Status)
	}
	if _, err := svc.Schedule(wo.ID, time.Time{}); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("schedule without a time: err = %v, want invalid", err)
	}

	if _, err := svc.Transition(wo.ID, model.StatusCancelled, "customer withdrew"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := svc.Schedule(wo.ID, start); !errors.Is(err, errs.ErrIllegalTransition) {
		t.Fatalf("schedule a cancelled order: err = %v, want illegal transition", err)
	}
}

func TestAssignRequiresAKnownTechnicianAndAnOpenOrder(t *testing.T) {
	svc, _ := newService(t)
	wo, err := svc.Create(workorder.CreateRequest{Title: "job", SiteID: "SITE-A"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := svc.Assign(wo.ID, "TECH-NOPE"); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("unknown technician: err = %v, want not found", err)
	}
	assigned, err := svc.Assign(wo.ID, "TECH-1")
	if err != nil {
		t.Fatalf("assign: %v", err)
	}
	if assigned.Technician != "TECH-1" {
		t.Fatalf("technician = %q, want TECH-1", assigned.Technician)
	}

	if _, err := svc.Transition(wo.ID, model.StatusCancelled, ""); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := svc.Assign(wo.ID, "TECH-1"); !errors.Is(err, errs.ErrIllegalTransition) {
		t.Fatalf("assign a cancelled order: err = %v, want illegal transition", err)
	}
}

func TestLabelsAndPartsAreAccumulated(t *testing.T) {
	svc, _ := newService(t)
	wo, err := svc.Create(workorder.CreateRequest{
		Title:  "job",
		SiteID: "SITE-A",
		Labels: map[string]string{"crew": "alpha"},
		Parts:  []model.PartLine{{SKU: "P-AAA", Qty: 1}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := svc.SetLabel(wo.ID, "shift", "night"); err != nil {
		t.Fatalf("set label: %v", err)
	}
	if _, err := svc.SetLabel(wo.ID, " ", "x"); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("blank label key: err = %v, want invalid", err)
	}
	if _, err := svc.AddPart(wo.ID, model.PartLine{SKU: "P-BBB", Qty: 2}); err != nil {
		t.Fatalf("add part: %v", err)
	}
	if _, err := svc.AddPart(wo.ID, model.PartLine{SKU: "", Qty: 2}); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("part without sku: err = %v, want invalid", err)
	}

	got, err := svc.Get(wo.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Labels["crew"] != "alpha" || got.Labels["shift"] != "night" {
		t.Fatalf("labels = %v, want crew and shift", got.Labels)
	}
	if got.PartQty("P-BBB") != 2 {
		t.Fatalf("P-BBB qty = %d, want 2", got.PartQty("P-BBB"))
	}

	if _, err := svc.RemoveLabel(wo.ID, "crew"); err != nil {
		t.Fatalf("remove label: %v", err)
	}
	got, err = svc.Get(wo.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, ok := got.Label("crew"); ok {
		t.Fatalf("labels = %v, want crew removed", got.Labels)
	}
}

func TestImportKeepsSourceIdentifiersAndSkipsBadRows(t *testing.T) {
	svc, st := newService(t)

	result, err := svc.Import([]workorder.ImportRecord{
		{ID: "EXT-1", Title: "good row", SiteID: "SITE-A", Priority: "high", Status: "scheduled"},
		{ID: "EXT-2", Title: "no site", SiteID: "SITE-NOPE"},
		{ID: "", Title: "no id", SiteID: "SITE-A"},
		{ID: "EXT-4", Title: "", SiteID: "SITE-A"},
		{ID: "EXT-5", Title: "bad priority", SiteID: "SITE-A", Priority: "urgent"},
		{ID: "EXT-6", Title: "bad status", SiteID: "SITE-A", Status: "napping"},
		{ID: "EXT-7", Title: "bad schedule", SiteID: "SITE-A", ScheduledAt: "tomorrow"},
		{ID: "EXT-8", Title: "defaults", SiteID: "SITE-A"},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if len(result.Imported) != 2 {
		t.Fatalf("imported = %v, want EXT-1 and EXT-8", result.Imported)
	}
	if len(result.Skipped) != 6 {
		t.Fatalf("skipped = %v, want 6 rows", result.Skipped)
	}

	imported, err := st.WorkOrder("EXT-1")
	if err != nil {
		t.Fatalf("read imported order: %v", err)
	}
	if imported.Status != model.StatusScheduled || imported.Priority != model.PriorityHigh {
		t.Fatalf("imported order = %+v, want scheduled and high", imported)
	}

	defaults, err := st.WorkOrder("EXT-8")
	if err != nil {
		t.Fatalf("read imported order: %v", err)
	}
	if defaults.Status != model.StatusScheduled || defaults.Priority != model.PriorityNormal {
		t.Fatalf("imported defaults = %+v, want scheduled and normal", defaults)
	}
}

func TestQueueOrdersByPriorityThenSchedule(t *testing.T) {
	svc, _ := newService(t)

	specs := []struct {
		title    string
		priority model.Priority
		offset   time.Duration
	}{
		{"low late", model.PriorityLow, 8 * time.Hour},
		{"critical late", model.PriorityCritical, 6 * time.Hour},
		{"critical early", model.PriorityCritical, 2 * time.Hour},
		{"normal", model.PriorityNormal, time.Hour},
	}
	for _, spec := range specs {
		wo, err := svc.Create(workorder.CreateRequest{Title: spec.title, SiteID: "SITE-A", Priority: spec.priority})
		if err != nil {
			t.Fatalf("create %s: %v", spec.title, err)
		}
		if _, err := svc.Schedule(wo.ID, start.Add(spec.offset)); err != nil {
			t.Fatalf("schedule %s: %v", spec.title, err)
		}
	}

	queue := svc.Queue("SITE-A")
	want := []string{"critical early", "critical late", "normal", "low late"}
	if len(queue) != len(want) {
		t.Fatalf("queue length = %d, want %d", len(queue), len(want))
	}
	for i, title := range want {
		if queue[i].Title != title {
			t.Fatalf("queue = %v, want %v", titles(queue), want)
		}
	}
}

func titles(orders []*model.WorkOrder) []string {
	out := make([]string, 0, len(orders))
	for _, wo := range orders {
		out = append(out, wo.Title)
	}
	return out
}
