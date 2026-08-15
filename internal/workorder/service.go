// Package workorder implements the work order lifecycle service.
//
// It owns the status state machine, the block and resume handling, labels,
// spare part lines and the bulk import used by the CLI.
package workorder

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"opsflow/internal/errs"
	"opsflow/internal/model"
	"opsflow/internal/store"
)

// OpError annotates a failed work order operation with the record it touched.
//
// It keeps the underlying cause reachable so callers can classify the failure
// with errors.Is against the sentinels in package errs.
type OpError struct {
	Op  string
	ID  string
	Err error
}

// Error implements error.
func (e *OpError) Error() string {
	if e.ID == "" {
		return fmt.Sprintf("%s: %s", e.Op, e.Err)
	}
	return fmt.Sprintf("%s %s: %s", e.Op, e.ID, e.Err)
}

// Unwrap exposes the cause behind the annotation.
func (e *OpError) Unwrap() error { return e.Err }

// annotate labels a missing record with the operation that looked it up.
//
// Failures that already carry their own context, such as an illegal status
// transition, are returned unchanged.
func annotate(op, id string, err error) error {
	if err == nil {
		return nil
	}
	if !errors.Is(err, errs.ErrNotFound) {
		return err
	}
	return &OpError{Op: op, ID: id, Err: fmt.Errorf("%s", err)}
}

// allowedTransitions is the work order state machine. The key is the current
// status, the value lists every status the order may move to next.
var allowedTransitions = map[model.Status][]model.Status{
	model.StatusDraft:      {model.StatusScheduled, model.StatusCancelled},
	model.StatusScheduled:  {model.StatusDispatched, model.StatusCancelled},
	model.StatusDispatched: {model.StatusInProgress, model.StatusBlocked, model.StatusCancelled},
	model.StatusInProgress: {model.StatusBlocked, model.StatusCompleted},
	model.StatusBlocked:    {model.StatusInProgress, model.StatusDispatched, model.StatusCancelled},
	model.StatusCompleted:  {},
	model.StatusCancelled:  {},
}

// CanTransition reports whether the state machine allows from -> to.
func CanTransition(from, to model.Status) bool {
	for _, candidate := range allowedTransitions[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

// NextStatuses lists the statuses reachable from the given status.
func NextStatuses(from model.Status) []model.Status {
	out := make([]model.Status, len(allowedTransitions[from]))
	copy(out, allowedTransitions[from])
	return out
}

// Clock returns the current time; tests inject a fixed clock.
type Clock func() time.Time

// Service implements the work order use cases on top of a store.
type Service struct {
	store *store.Store
	now   Clock
}

// New builds a service. A nil clock falls back to time.Now.
func New(st *store.Store, now Clock) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, now: now}
}

// CreateRequest is the payload accepted by Create.
type CreateRequest struct {
	Title       string            `json:"title"`
	SiteID      string            `json:"site_id"`
	AssetID     string            `json:"asset_id"`
	Priority    model.Priority    `json:"priority"`
	ScheduledAt string            `json:"scheduled_at,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Parts       []model.PartLine  `json:"parts,omitempty"`
}

// Create registers a new draft work order.
func (s *Service) Create(req CreateRequest) (*model.WorkOrder, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return nil, fmt.Errorf("create work order: title is required: %w", errs.ErrInvalid)
	}
	if req.SiteID == "" {
		return nil, fmt.Errorf("create work order: site_id is required: %w", errs.ErrInvalid)
	}
	if _, err := s.store.Site(req.SiteID); err != nil {
		return nil, annotate("create work order site", req.SiteID, err)
	}
	priority := req.Priority
	if priority == "" {
		priority = model.PriorityNormal
	}
	if !model.ValidPriority(priority) {
		return nil, fmt.Errorf("create work order: unknown priority %q: %w", priority, errs.ErrInvalid)
	}
	if req.AssetID != "" {
		if _, err := s.store.Asset(req.AssetID); err != nil {
			return nil, annotate("create work order asset", req.AssetID, err)
		}
	}

	wo := model.NewWorkOrder(s.store.NextWorkOrderID(), title, req.SiteID, req.AssetID, priority, s.now())
	for k, v := range req.Labels {
		wo.Labels[k] = v
	}
	wo.Parts = append(wo.Parts, req.Parts...)
	if req.ScheduledAt != "" {
		at, err := time.Parse(time.RFC3339, req.ScheduledAt)
		if err != nil {
			return nil, fmt.Errorf("create work order: scheduled_at %q: %w", req.ScheduledAt, errs.ErrInvalid)
		}
		wo.ScheduledAt = at
	}
	if err := s.store.CreateWorkOrder(wo); err != nil {
		return nil, err
	}
	return wo.Clone(), nil
}

// Get returns the stored work order.
func (s *Service) Get(id string) (*model.WorkOrder, error) {
	wo, err := s.store.WorkOrder(id)
	if err != nil {
		return nil, annotate("get work order", id, err)
	}
	return wo, nil
}

// List returns the work orders matching filter.
func (s *Service) List(filter store.WorkOrderFilter) []*model.WorkOrder {
	return s.store.ListWorkOrders(filter)
}

// Transition moves a work order to the next status.
//
// Blocking and resuming are handled by Block and Resume because they have to
// remember the status the order returns to.
func (s *Service) Transition(id string, next model.Status, note string) (*model.WorkOrder, error) {
	if !model.ValidStatus(next) {
		return nil, fmt.Errorf("transition work order %s: unknown status %q: %w", id, next, errs.ErrInvalid)
	}
	if next == model.StatusBlocked {
		return nil, fmt.Errorf("transition work order %s: use the block endpoint: %w", id, errs.ErrInvalid)
	}

	var out *model.WorkOrder
	err := s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		if !CanTransition(wo.Status, next) {
			return fmt.Errorf("transition work order %s from %s to %s: %w", id, wo.Status, next, errs.ErrIllegalTransition)
		}
		now := s.now()
		from := wo.Status
		wo.Status = next
		switch next {
		case model.StatusInProgress:
			if wo.StartedAt.IsZero() {
				wo.StartedAt = now
			}
			wo.ResumeFrom = ""
		case model.StatusCompleted:
			wo.CompletedAt = now
			wo.ResumeFrom = ""
		case model.StatusCancelled:
			wo.ResumeFrom = ""
		}
		wo.History = append(wo.History, model.Event{At: now, From: from, To: next, Note: note})
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("transition work order", id, err)
	}
	return out, nil
}

// Schedule sets the planned start and moves a draft order to scheduled.
func (s *Service) Schedule(id string, at time.Time) (*model.WorkOrder, error) {
	if at.IsZero() {
		return nil, fmt.Errorf("schedule work order %s: scheduled_at is required: %w", id, errs.ErrInvalid)
	}
	var out *model.WorkOrder
	err := s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		if wo.Status != model.StatusDraft && wo.Status != model.StatusScheduled {
			return fmt.Errorf("schedule work order %s in status %s: %w", id, wo.Status, errs.ErrIllegalTransition)
		}
		now := s.now()
		from := wo.Status
		wo.ScheduledAt = at
		wo.Status = model.StatusScheduled
		wo.History = append(wo.History, model.Event{At: now, From: from, To: model.StatusScheduled, Note: "scheduled"})
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("schedule work order", id, err)
	}
	return out, nil
}

// Assign attaches a technician to the work order.
func (s *Service) Assign(id, technicianID string) (*model.WorkOrder, error) {
	tech, err := s.store.Technician(technicianID)
	if err != nil {
		return nil, annotate("assign technician", technicianID, err)
	}
	var out *model.WorkOrder
	err = s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		if wo.Status.Terminal() {
			return fmt.Errorf("assign work order %s in status %s: %w", id, wo.Status, errs.ErrIllegalTransition)
		}
		wo.Technician = tech.ID
		wo.History = append(wo.History, model.Event{
			At:   s.now(),
			From: wo.Status,
			To:   wo.Status,
			Note: "assigned " + tech.ID,
		})
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("assign work order", id, err)
	}
	return out, nil
}

// Block puts a work order on hold and remembers where it has to resume.
func (s *Service) Block(id, reason string) (*model.WorkOrder, error) {
	var out *model.WorkOrder
	err := s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		if !CanTransition(wo.Status, model.StatusBlocked) {
			return fmt.Errorf("block work order %s in status %s: %w", id, wo.Status, errs.ErrIllegalTransition)
		}
		now := s.now()
		from := wo.Status
		wo.ResumeFrom = wo.Status
		wo.Status = model.StatusBlocked
		wo.BlockedAt = now
		wo.History = append(wo.History, model.Event{At: now, From: from, To: model.StatusBlocked, Note: reason})
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("block work order", id, err)
	}
	return out, nil
}

// Resume clears the blocker and returns the order to the status recorded by
// Block. The time spent on hold is accumulated so the SLA clock can be paused.
func (s *Service) Resume(id string) (*model.WorkOrder, error) {
	var out *model.WorkOrder
	err := s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		if wo.Status != model.StatusBlocked {
			return fmt.Errorf("resume work order %s in status %s: %w", id, wo.Status, errs.ErrIllegalTransition)
		}
		target := wo.ResumeFrom
		if target == "" || target == model.StatusBlocked {
			target = model.StatusDispatched
		}
		now := s.now()
		if !wo.BlockedAt.IsZero() {
			paused := int(now.Sub(wo.BlockedAt).Minutes())
			if paused > 0 {
				wo.BlockedMinutes += paused
			}
			wo.BlockedAt = time.Time{}
		}
		wo.Status = target
		wo.ResumeFrom = ""
		if target == model.StatusInProgress && wo.StartedAt.IsZero() {
			wo.StartedAt = now
		}
		wo.History = append(wo.History, model.Event{At: now, From: model.StatusBlocked, To: target, Note: "resumed"})
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("resume work order", id, err)
	}
	return out, nil
}

// SetLabel stores a label on the work order.
func (s *Service) SetLabel(id, key, value string) (*model.WorkOrder, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("set label on %s: key is required: %w", id, errs.ErrInvalid)
	}
	var out *model.WorkOrder
	err := s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		if wo.Labels == nil {
			wo.Labels = map[string]string{}
		}
		wo.Labels[key] = value
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("set label", id, err)
	}
	return out, nil
}

// RemoveLabel drops a label from the work order.
func (s *Service) RemoveLabel(id, key string) (*model.WorkOrder, error) {
	var out *model.WorkOrder
	err := s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		delete(wo.Labels, key)
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("remove label", id, err)
	}
	return out, nil
}

// AddPart appends a spare part requirement to the work order.
func (s *Service) AddPart(id string, line model.PartLine) (*model.WorkOrder, error) {
	if line.SKU == "" || line.Qty <= 0 {
		return nil, fmt.Errorf("add part to %s: sku and positive qty are required: %w", id, errs.ErrInvalid)
	}
	var out *model.WorkOrder
	err := s.store.UpdateWorkOrder(id, func(wo *model.WorkOrder) error {
		wo.Parts = append(wo.Parts, line)
		out = wo.Clone()
		return nil
	})
	if err != nil {
		return nil, annotate("add part", id, err)
	}
	return out, nil
}

// ImportRecord is one row of the bulk import file.
type ImportRecord struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	SiteID      string `json:"site_id"`
	AssetID     string `json:"asset_id"`
	Priority    string `json:"priority"`
	Status      string `json:"status"`
	ScheduledAt string `json:"scheduled_at"`
}

// ImportResult reports the outcome of a bulk import.
type ImportResult struct {
	Imported []string `json:"imported"`
	Skipped  []string `json:"skipped"`
}

// Import loads externally maintained work orders.
//
// Imported rows keep the identifier, status and schedule of the source system
// instead of starting a fresh lifecycle.
func (s *Service) Import(records []ImportRecord) (ImportResult, error) {
	result := ImportResult{Imported: []string{}, Skipped: []string{}}
	for _, rec := range records {
		id := strings.TrimSpace(rec.ID)
		if id == "" || strings.TrimSpace(rec.Title) == "" {
			result.Skipped = append(result.Skipped, rec.ID)
			continue
		}
		if _, err := s.store.Site(rec.SiteID); err != nil {
			result.Skipped = append(result.Skipped, id)
			continue
		}
		priority := model.Priority(rec.Priority)
		if priority == "" {
			priority = model.PriorityNormal
		}
		if !model.ValidPriority(priority) {
			result.Skipped = append(result.Skipped, id)
			continue
		}
		status := model.Status(rec.Status)
		if status == "" {
			status = model.StatusScheduled
		}
		if !model.ValidStatus(status) {
			result.Skipped = append(result.Skipped, id)
			continue
		}

		now := s.now()
		wo := &model.WorkOrder{
			ID:        id,
			Title:     strings.TrimSpace(rec.Title),
			SiteID:    rec.SiteID,
			AssetID:   rec.AssetID,
			Priority:  priority,
			Status:    status,
			Parts:     []model.PartLine{},
			CreatedAt: now,
			History: []model.Event{{
				At:   now,
				From: status,
				To:   status,
				Note: "imported",
			}},
		}
		if rec.ScheduledAt != "" {
			at, err := time.Parse(time.RFC3339, rec.ScheduledAt)
			if err != nil {
				result.Skipped = append(result.Skipped, id)
				continue
			}
			wo.ScheduledAt = at
		}
		if err := s.store.PutWorkOrder(wo); err != nil {
			return result, err
		}
		result.Imported = append(result.Imported, id)
	}
	sort.Strings(result.Imported)
	return result, nil
}

// Queue orders open work orders by priority weight, then by planned start.
func (s *Service) Queue(siteID string) []*model.WorkOrder {
	open := s.store.ListWorkOrders(store.WorkOrderFilter{SiteID: siteID, OpenOnly: true})
	sort.SliceStable(open, func(i, j int) bool {
		if open[i].Priority.Weight() != open[j].Priority.Weight() {
			return open[i].Priority.Weight() > open[j].Priority.Weight()
		}
		ti, tj := open[i].ScheduledAt, open[j].ScheduledAt
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return open[i].ID < open[j].ID
	})
	return open
}
