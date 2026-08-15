package api_test

import (
	"net/http"
	"testing"
	"time"
)

// prepareOrder creates a work order and drives it up to the requested status.
func (e *env) prepareOrder(title string, upTo string) string {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/workorders", map[string]any{
		"title":   title,
		"site_id": "SITE-NORTH",
	})
	e.expectStatus(rec, http.StatusCreated, "create work order")
	var created workOrderBody
	e.decodeBody(rec, &created)

	rec = e.do(http.MethodPost, "/api/workorders/"+created.ID+"/schedule", map[string]any{
		"scheduled_at": baseTime.Add(time.Hour).Format(time.RFC3339),
	})
	e.expectStatus(rec, http.StatusOK, "schedule work order")

	for _, status := range []string{"dispatched", "in_progress"} {
		rec = e.do(http.MethodPost, "/api/workorders/"+created.ID+"/transition", map[string]any{"status": status})
		e.expectStatus(rec, http.StatusOK, "transition to "+status)
		if status == upTo {
			break
		}
	}
	return created.ID
}

// TestResumeReturnsOrderToTheStatusItWasBlockedIn covers the hold and resume
// flow: an order that goes on hold has to come back exactly where it stopped.
func TestResumeReturnsOrderToTheStatusItWasBlockedIn(t *testing.T) {
	env := newEnv(t)
	id := env.prepareOrder("replace shaft seal", "in_progress")

	rec := env.do(http.MethodPost, "/api/workorders/"+id+"/block", map[string]any{"reason": "waiting for parts"})
	env.expectStatus(rec, http.StatusOK, "block work order")

	var blocked workOrderBody
	env.decodeBody(rec, &blocked)
	if blocked.Status != "blocked" {
		t.Fatalf("status after block = %q, want blocked", blocked.Status)
	}

	env.clock.Advance(90 * time.Minute)

	rec = env.do(http.MethodPost, "/api/workorders/"+id+"/resume", nil)
	env.expectStatus(rec, http.StatusOK, "resume work order")

	var resumed workOrderBody
	env.decodeBody(rec, &resumed)
	if resumed.Status != "in_progress" {
		t.Fatalf("status after resume = %q, want in_progress", resumed.Status)
	}
	if resumed.ResumeFrom != "" {
		t.Fatalf("resume_from after resume = %q, want empty", resumed.ResumeFrom)
	}
	if resumed.BlockedMinutes != 90 {
		t.Fatalf("blocked_minutes = %d, want 90", resumed.BlockedMinutes)
	}

	last := resumed.History[len(resumed.History)-1]
	if last.From != "blocked" || last.To != "in_progress" {
		t.Fatalf("last history event = %s -> %s, want blocked -> in_progress", last.From, last.To)
	}

	// A resumed order continues where it stopped, so it can be completed
	// straight away without being dispatched and started again.
	rec = env.do(http.MethodPost, "/api/workorders/"+id+"/transition", map[string]any{"status": "completed"})
	env.expectStatus(rec, http.StatusOK, "complete resumed work order")

	final := env.getWorkOrder(id)
	if final.Status != "completed" {
		t.Fatalf("final status = %q, want completed", final.Status)
	}
}

// TestResumeFromDispatchedHoldKeepsDispatchedStatus is the control case: an
// order blocked before the technician started returns to dispatched.
func TestResumeFromDispatchedHoldKeepsDispatchedStatus(t *testing.T) {
	env := newEnv(t)
	id := env.prepareOrder("check pump alignment", "dispatched")

	rec := env.do(http.MethodPost, "/api/workorders/"+id+"/block", map[string]any{"reason": "site closed"})
	env.expectStatus(rec, http.StatusOK, "block work order")

	env.clock.Advance(30 * time.Minute)

	rec = env.do(http.MethodPost, "/api/workorders/"+id+"/resume", nil)
	env.expectStatus(rec, http.StatusOK, "resume work order")

	var resumed workOrderBody
	env.decodeBody(rec, &resumed)
	if resumed.Status != "dispatched" {
		t.Fatalf("status after resume = %q, want dispatched", resumed.Status)
	}
	if resumed.BlockedMinutes != 30 {
		t.Fatalf("blocked_minutes = %d, want 30", resumed.BlockedMinutes)
	}
}

// TestBlockAndResumeGuards covers the rejected hold requests.
func TestBlockAndResumeGuards(t *testing.T) {
	env := newEnv(t)

	// A draft order cannot be put on hold.
	rec := env.do(http.MethodPost, "/api/workorders", map[string]any{
		"title":   "draft only",
		"site_id": "SITE-NORTH",
	})
	env.expectStatus(rec, http.StatusCreated, "create work order")
	var draft workOrderBody
	env.decodeBody(rec, &draft)

	rec = env.do(http.MethodPost, "/api/workorders/"+draft.ID+"/block", map[string]any{"reason": "no"})
	env.expectStatus(rec, http.StatusConflict, "block a draft order")

	// An order that is not on hold cannot be resumed.
	rec = env.do(http.MethodPost, "/api/workorders/WO-0002/resume", nil)
	env.expectStatus(rec, http.StatusConflict, "resume an order that is not blocked")
}

// TestBlockedOrdersAppearInTheFleetSummary checks that the summary follows the
// hold state of the fleet.
func TestBlockedOrdersAppearInTheFleetSummary(t *testing.T) {
	env := newEnv(t)
	id := env.prepareOrder("replace filter mat", "in_progress")

	rec := env.do(http.MethodPost, "/api/workorders/"+id+"/block", map[string]any{"reason": "waiting for crane"})
	env.expectStatus(rec, http.StatusOK, "block work order")

	if got := env.summaryBlockedOrders(); got != 1 {
		t.Fatalf("blocked_orders while on hold = %d, want 1", got)
	}

	env.clock.Advance(45 * time.Minute)
	rec = env.do(http.MethodPost, "/api/workorders/"+id+"/resume", nil)
	env.expectStatus(rec, http.StatusOK, "resume work order")

	if got := env.summaryBlockedOrders(); got != 0 {
		t.Fatalf("blocked_orders after resume = %d, want 0", got)
	}
	if got := env.summaryPausedMinutes(); got != 45 {
		t.Fatalf("paused_minutes = %d, want 45", got)
	}
}

func (e *env) summaryBlockedOrders() int {
	e.t.Helper()
	return e.summary().BlockedOrders
}

func (e *env) summaryPausedMinutes() int {
	e.t.Helper()
	return e.summary().PausedMinutes
}

type summaryBody struct {
	BlockedOrders int `json:"blocked_orders"`
	PausedMinutes int `json:"paused_minutes"`
}

func (e *env) summary() summaryBody {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/report/summary", nil)
	e.expectStatus(rec, http.StatusOK, "summary")
	var body summaryBody
	e.decodeBody(rec, &body)
	return body
}
