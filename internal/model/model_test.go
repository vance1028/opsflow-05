package model_test

import (
	"reflect"
	"testing"
	"time"

	"opsflow/internal/model"
)

var when = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

func TestStatusClassification(t *testing.T) {
	if len(model.KnownStatuses()) != 7 {
		t.Fatalf("known statuses = %d, want 7", len(model.KnownStatuses()))
	}
	if !model.ValidStatus(model.StatusBlocked) || model.ValidStatus(model.Status("napping")) {
		t.Fatal("status validation is wrong")
	}
	for _, status := range []model.Status{model.StatusCompleted, model.StatusCancelled} {
		if !status.Terminal() || status.Open() {
			t.Fatalf("%s must be terminal", status)
		}
	}
	for _, status := range []model.Status{model.StatusDraft, model.StatusScheduled, model.StatusDispatched, model.StatusInProgress, model.StatusBlocked} {
		if status.Terminal() || !status.Open() {
			t.Fatalf("%s must be open", status)
		}
	}
}

func TestPriorityWeightsAreOrdered(t *testing.T) {
	priorities := model.KnownPriorities()
	if len(priorities) != 4 {
		t.Fatalf("priorities = %d, want 4", len(priorities))
	}
	for i := 1; i < len(priorities); i++ {
		if priorities[i-1].Weight() >= priorities[i].Weight() {
			t.Fatalf("%s must weigh less than %s", priorities[i-1], priorities[i])
		}
	}
	if model.Priority("urgent").Weight() != 0 {
		t.Fatal("unknown priority must weigh zero")
	}
	if model.ValidPriority(model.Priority("urgent")) {
		t.Fatal("urgent must not be a valid priority")
	}
}

func TestNewWorkOrderInitialisesCollections(t *testing.T) {
	wo := model.NewWorkOrder("WO-1", "job", "SITE-A", "AST-1", model.PriorityHigh, when)
	if wo.Labels == nil || wo.Parts == nil || wo.History == nil {
		t.Fatalf("collections must be initialised: %+v", wo)
	}
	if wo.Status != model.StatusDraft {
		t.Fatalf("status = %q, want draft", wo.Status)
	}
}

func TestCloneIsDeep(t *testing.T) {
	wo := model.NewWorkOrder("WO-1", "job", "SITE-A", "AST-1", model.PriorityHigh, when)
	wo.Labels["crew"] = "alpha"
	wo.Parts = append(wo.Parts, model.PartLine{SKU: "P-AAA", Qty: 2})
	wo.History = append(wo.History, model.Event{At: when, From: model.StatusDraft, To: model.StatusDraft})

	clone := wo.Clone()
	clone.Labels["crew"] = "bravo"
	clone.Parts[0].Qty = 99
	clone.History[0].Note = "tampered"

	if wo.Labels["crew"] != "alpha" {
		t.Fatalf("labels leaked: %v", wo.Labels)
	}
	if wo.Parts[0].Qty != 2 {
		t.Fatalf("parts leaked: %+v", wo.Parts)
	}
	if wo.History[0].Note != "" {
		t.Fatalf("history leaked: %+v", wo.History)
	}
	if (*model.WorkOrder)(nil).Clone() != nil {
		t.Fatal("cloning nil must return nil")
	}
}

func TestPartQtyAggregatesRepeatedLines(t *testing.T) {
	wo := model.NewWorkOrder("WO-1", "job", "SITE-A", "", model.PriorityNormal, when)
	wo.Parts = []model.PartLine{{SKU: "P-AAA", Qty: 2}, {SKU: "P-BBB", Qty: 1}, {SKU: "P-AAA", Qty: 3}}
	if got := wo.PartQty("P-AAA"); got != 5 {
		t.Fatalf("P-AAA qty = %d, want 5", got)
	}
	if got := wo.PartQty("P-ZZZ"); got != 0 {
		t.Fatalf("unknown sku qty = %d, want 0", got)
	}
}

func TestLabelHelpersHandleMissingMap(t *testing.T) {
	wo := &model.WorkOrder{ID: "WO-1"}
	if _, ok := wo.Label("crew"); ok {
		t.Fatal("a work order without labels must not report a label")
	}
	if got := wo.LabelKeys(); len(got) != 0 {
		t.Fatalf("label keys = %v, want none", got)
	}

	wo.Labels = map[string]string{"zone": "b", "crew": "alpha"}
	if got := wo.LabelKeys(); !reflect.DeepEqual(got, []string{"crew", "zone"}) {
		t.Fatalf("label keys = %v, want sorted keys", got)
	}
}

func TestSiteOpenHours(t *testing.T) {
	if got := (model.Site{OpenHour: 8, ShutHour: 18}).OpenHours(); got != 10 {
		t.Fatalf("open hours = %d, want 10", got)
	}
	if got := (model.Site{OpenHour: 18, ShutHour: 8}).OpenHours(); got != 0 {
		t.Fatalf("inverted open hours = %d, want 0", got)
	}
}

func TestPartAvailableNeverGoesNegative(t *testing.T) {
	if got := (model.Part{OnHand: 5, Reserved: 2}).Available(); got != 3 {
		t.Fatalf("available = %d, want 3", got)
	}
	if got := (model.Part{OnHand: 1, Reserved: 4}).Available(); got != 0 {
		t.Fatalf("oversubscribed available = %d, want 0", got)
	}
	if (*model.Part)(nil).Clone() != nil {
		t.Fatal("cloning a nil part must return nil")
	}
}
