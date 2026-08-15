// Package dispatch turns work order batches into runner jobs and executes them.
package dispatch

import (
	"context"
	"fmt"
	"sort"

	"opsflow/internal/errs"
	"opsflow/internal/inventory"
	"opsflow/internal/model"
	"opsflow/internal/runner"
	"opsflow/internal/workorder"
)

// Job kinds understood by the handler.
const (
	KindReserveParts = "reserve_parts"
	KindDispatch     = "dispatch"
	KindStart        = "start"
	KindComplete     = "complete"
	KindResume       = "resume"
)

// KnownKinds lists every supported job kind.
func KnownKinds() []string {
	return []string{KindReserveParts, KindDispatch, KindStart, KindComplete, KindResume}
}

// Handler executes maintenance jobs against the work order services.
type Handler struct {
	orders *workorder.Service
	parts  *inventory.Service
}

// New builds a dispatch handler.
func New(orders *workorder.Service, parts *inventory.Service) *Handler {
	return &Handler{orders: orders, parts: parts}
}

// Execute implements runner.Handler.
func (h *Handler) Execute(ctx context.Context, job runner.Job) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("job %s: %w", job.ID, err)
	}
	wo, err := h.orders.Get(job.WorkOrderID)
	if err != nil {
		return fmt.Errorf("job %s: %w", job.ID, err)
	}
	switch job.Kind {
	case KindReserveParts:
		if err := h.parts.ReserveForWorkOrder(wo.ID); err != nil {
			return fmt.Errorf("job %s: %w", job.ID, err)
		}
		return nil
	case KindDispatch:
		return h.transition(job, wo.ID, model.StatusDispatched)
	case KindStart:
		return h.transition(job, wo.ID, model.StatusInProgress)
	case KindComplete:
		return h.transition(job, wo.ID, model.StatusCompleted)
	case KindResume:
		if _, err := h.orders.Resume(wo.ID); err != nil {
			return fmt.Errorf("job %s: %w", job.ID, err)
		}
		return nil
	default:
		return fmt.Errorf("job %s: unknown kind %q: %w", job.ID, job.Kind, errs.ErrInvalid)
	}
}

func (h *Handler) transition(job runner.Job, workOrderID string, next model.Status) error {
	if _, err := h.orders.Transition(workOrderID, next, "batch "+job.Kind); err != nil {
		return fmt.Errorf("job %s: %w", job.ID, err)
	}
	return nil
}

// PlanJobs builds one job of the given kind per work order identifier.
func PlanJobs(kind string, workOrderIDs []string) []runner.Job {
	ids := make([]string, len(workOrderIDs))
	copy(ids, workOrderIDs)
	sort.Strings(ids)
	jobs := make([]runner.Job, 0, len(ids))
	for i, id := range ids {
		jobs = append(jobs, runner.Job{
			ID:          fmt.Sprintf("%s-%03d", kind, i+1),
			WorkOrderID: id,
			Kind:        kind,
		})
	}
	return jobs
}

// PlanBatch builds a batch for every open work order of a site.
func PlanBatch(orders *workorder.Service, siteID, kind string) []runner.Job {
	queue := orders.Queue(siteID)
	ids := make([]string, 0, len(queue))
	for _, wo := range queue {
		ids = append(ids, wo.ID)
	}
	return PlanJobs(kind, ids)
}
