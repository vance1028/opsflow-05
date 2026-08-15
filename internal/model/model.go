// Package model holds the opsflow domain types.
//
// opsflow tracks field maintenance work orders: every order belongs to a site,
// targets one asset, consumes spare parts and walks a fixed lifecycle from
// draft to completed.
package model

import (
	"sort"
	"time"
)

// Status is a position in the work order lifecycle.
type Status string

// Work order lifecycle statuses.
const (
	StatusDraft      Status = "draft"
	StatusScheduled  Status = "scheduled"
	StatusDispatched Status = "dispatched"
	StatusInProgress Status = "in_progress"
	StatusBlocked    Status = "blocked"
	StatusCompleted  Status = "completed"
	StatusCancelled  Status = "cancelled"
)

// Priority drives the response time promised to the customer.
type Priority string

// Work order priorities.
const (
	PriorityLow      Priority = "low"
	PriorityNormal   Priority = "normal"
	PriorityHigh     Priority = "high"
	PriorityCritical Priority = "critical"
)

// KnownStatuses lists every status the state machine accepts.
func KnownStatuses() []Status {
	return []Status{
		StatusDraft,
		StatusScheduled,
		StatusDispatched,
		StatusInProgress,
		StatusBlocked,
		StatusCompleted,
		StatusCancelled,
	}
}

// ValidStatus reports whether s is a known lifecycle status.
func ValidStatus(s Status) bool {
	for _, known := range KnownStatuses() {
		if known == s {
			return true
		}
	}
	return false
}

// Terminal reports whether s ends the lifecycle.
func (s Status) Terminal() bool {
	return s == StatusCompleted || s == StatusCancelled
}

// Open reports whether s still needs field work.
func (s Status) Open() bool {
	return !s.Terminal()
}

// KnownPriorities lists every accepted priority, most urgent last.
func KnownPriorities() []Priority {
	return []Priority{PriorityLow, PriorityNormal, PriorityHigh, PriorityCritical}
}

// ValidPriority reports whether p is a known priority.
func ValidPriority(p Priority) bool {
	for _, known := range KnownPriorities() {
		if known == p {
			return true
		}
	}
	return false
}

// Weight ranks priorities so queues can order work deterministically.
func (p Priority) Weight() int {
	switch p {
	case PriorityCritical:
		return 40
	case PriorityHigh:
		return 30
	case PriorityNormal:
		return 20
	case PriorityLow:
		return 10
	default:
		return 0
	}
}

// Event records one lifecycle change of a work order.
type Event struct {
	At   time.Time `json:"at"`
	From Status    `json:"from"`
	To   Status    `json:"to"`
	Note string    `json:"note,omitempty"`
}

// PartLine is one spare part requirement of a work order.
type PartLine struct {
	SKU string `json:"sku"`
	Qty int    `json:"qty"`
}

// WorkOrder is the central aggregate of opsflow.
type WorkOrder struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	SiteID   string   `json:"site_id"`
	AssetID  string   `json:"asset_id"`
	Priority Priority `json:"priority"`
	Status   Status   `json:"status"`

	// ResumeFrom keeps the status a blocked order has to return to once the
	// blocker is cleared. It is empty while the order is not blocked.
	ResumeFrom Status `json:"resume_from,omitempty"`

	Labels map[string]string `json:"labels,omitempty"`
	Parts  []PartLine        `json:"parts,omitempty"`

	CreatedAt   time.Time `json:"created_at"`
	ScheduledAt time.Time `json:"scheduled_at,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	BlockedAt   time.Time `json:"blocked_at,omitempty"`
	CompletedAt time.Time `json:"completed_at,omitempty"`

	// BlockedMinutes is the accumulated time the order spent on hold. The SLA
	// clock is paused for that many minutes.
	BlockedMinutes int `json:"blocked_minutes"`

	Technician string  `json:"technician,omitempty"`
	History    []Event `json:"history,omitempty"`
}

// NewWorkOrder builds a draft work order with every collection initialised.
func NewWorkOrder(id, title, siteID, assetID string, priority Priority, createdAt time.Time) *WorkOrder {
	return &WorkOrder{
		ID:        id,
		Title:     title,
		SiteID:    siteID,
		AssetID:   assetID,
		Priority:  priority,
		Status:    StatusDraft,
		Labels:    map[string]string{},
		Parts:     []PartLine{},
		CreatedAt: createdAt,
		History:   []Event{},
	}
}

// Clone returns a deep copy so callers cannot mutate stored state by accident.
func (w *WorkOrder) Clone() *WorkOrder {
	if w == nil {
		return nil
	}
	out := *w
	if w.Labels != nil {
		out.Labels = make(map[string]string, len(w.Labels))
		for k, v := range w.Labels {
			out.Labels[k] = v
		}
	}
	if w.Parts != nil {
		out.Parts = make([]PartLine, len(w.Parts))
		copy(out.Parts, w.Parts)
	}
	if w.History != nil {
		out.History = make([]Event, len(w.History))
		copy(out.History, w.History)
	}
	return &out
}

// PartQty returns the requested quantity for sku, or zero.
func (w *WorkOrder) PartQty(sku string) int {
	total := 0
	for _, line := range w.Parts {
		if line.SKU == sku {
			total += line.Qty
		}
	}
	return total
}

// Label returns the label value and whether it was set.
func (w *WorkOrder) Label(key string) (string, bool) {
	if w.Labels == nil {
		return "", false
	}
	v, ok := w.Labels[key]
	return v, ok
}

// LabelKeys returns the label keys in ascending order.
func (w *WorkOrder) LabelKeys() []string {
	keys := make([]string, 0, len(w.Labels))
	for k := range w.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Site is a physical location that owns assets.
type Site struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Region   string `json:"region"`
	OpenHour int    `json:"open_hour"`
	ShutHour int    `json:"shut_hour"`
	// Warehouse is the stock location that serves this site.
	Warehouse string `json:"warehouse"`
}

// OpenHours returns the number of hours the site is staffed per work day.
func (s Site) OpenHours() int {
	if s.ShutHour <= s.OpenHour {
		return 0
	}
	return s.ShutHour - s.OpenHour
}

// Asset is a serviceable machine installed at a site.
type Asset struct {
	ID       string   `json:"id"`
	SiteID   string   `json:"site_id"`
	Model    string   `json:"model"`
	Critical bool     `json:"critical"`
	Parts    []string `json:"parts,omitempty"`
}

// Part is a spare part tracked per warehouse.
type Part struct {
	SKU       string `json:"sku"`
	Name      string `json:"name"`
	Warehouse string `json:"warehouse"`
	OnHand    int    `json:"on_hand"`
	Reserved  int    `json:"reserved"`
}

// Available returns the quantity that can still be reserved.
func (p Part) Available() int {
	free := p.OnHand - p.Reserved
	if free < 0 {
		return 0
	}
	return free
}

// Clone copies the part value.
func (p *Part) Clone() *Part {
	if p == nil {
		return nil
	}
	out := *p
	return &out
}

// Technician is a field engineer that can be dispatched to a work order.
type Technician struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Region string   `json:"region"`
	Skills []string `json:"skills,omitempty"`
}

// HasSkill reports whether the technician is certified for skill.
func (t Technician) HasSkill(skill string) bool {
	for _, s := range t.Skills {
		if s == skill {
			return true
		}
	}
	return false
}

// Holiday marks a non-working calendar day, or a make-up working day.
type Holiday struct {
	Date      string `json:"date"`
	Name      string `json:"name"`
	IsWorkday bool   `json:"is_workday"`
}
