// Package report aggregates work order state into operational summaries.
package report

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"opsflow/internal/errs"
	"opsflow/internal/model"
	"opsflow/internal/sla"
	"opsflow/internal/store"
)

// Lookup is the subset of the work order service the report needs.
type Lookup interface {
	Get(id string) (*model.WorkOrder, error)
}

// Service builds the operational reports.
type Service struct {
	store  *store.Store
	orders Lookup
	policy sla.Policy
}

// New builds a report service.
func New(st *store.Store, orders Lookup, policy sla.Policy) *Service {
	return &Service{store: st, orders: orders, policy: policy}
}

// Summary is the fleet wide operational snapshot.
type Summary struct {
	GeneratedAt          time.Time        `json:"generated_at"`
	TotalOrders          int              `json:"total_orders"`
	OpenOrders           int              `json:"open_orders"`
	BlockedOrders        int              `json:"blocked_orders"`
	ByStatus             map[string]int   `json:"by_status"`
	ByPriority           map[string]int   `json:"by_priority"`
	BySite               map[string]int   `json:"by_site"`
	BreachedOrders       int              `json:"breached_orders"`
	AtRiskOrders         int              `json:"at_risk_orders"`
	AvgCompletionMinutes int              `json:"avg_completion_minutes"`
	PausedMinutes        int              `json:"paused_minutes"`
	SLA                  []sla.Assessment `json:"sla"`
}

// Build computes the fleet wide snapshot at now.
func (s *Service) Build(now time.Time) (Summary, error) {
	calendar := sla.NewCalendar(s.store.ListHolidays())
	orders := s.store.ListWorkOrders(store.WorkOrderFilter{})

	summary := Summary{
		GeneratedAt: now,
		TotalOrders: len(orders),
		ByStatus:    map[string]int{},
		ByPriority:  map[string]int{},
		BySite:      map[string]int{},
		SLA:         make([]sla.Assessment, 0, len(orders)),
	}

	completedCount := 0
	completedMinutes := 0
	for _, wo := range orders {
		summary.ByStatus[string(wo.Status)]++
		summary.ByPriority[string(wo.Priority)]++
		summary.BySite[wo.SiteID]++
		summary.PausedMinutes += wo.BlockedMinutes
		if wo.Status.Open() {
			summary.OpenOrders++
		}
		if wo.Status == model.StatusBlocked {
			summary.BlockedOrders++
		}
		if wo.Status == model.StatusCompleted && !wo.CompletedAt.IsZero() && !wo.CreatedAt.IsZero() {
			completedCount++
			completedMinutes += int(wo.CompletedAt.Sub(wo.CreatedAt).Minutes())
		}

		site, err := s.store.Site(wo.SiteID)
		if err != nil {
			if errors.Is(err, errs.ErrNotFound) {
				continue
			}
			return Summary{}, fmt.Errorf("report: site %s: %w", wo.SiteID, err)
		}
		assessment, err := s.policy.Evaluate(calendar, site, wo, now)
		if err != nil {
			return Summary{}, fmt.Errorf("report: work order %s: %w", wo.ID, err)
		}
		switch assessment.Health {
		case sla.HealthBreach:
			summary.BreachedOrders++
		case sla.HealthAtRisk:
			summary.AtRiskOrders++
		}
		summary.SLA = append(summary.SLA, assessment)
	}

	if completedCount > 0 {
		summary.AvgCompletionMinutes = completedMinutes / completedCount
	}
	sort.Slice(summary.SLA, func(i, j int) bool {
		return summary.SLA[i].WorkOrderID < summary.SLA[j].WorkOrderID
	})
	return summary, nil
}

// BacklogRow is one line of the per site backlog listing.
type BacklogRow struct {
	WorkOrderID string    `json:"work_order_id"`
	Title       string    `json:"title"`
	Status      string    `json:"status"`
	Priority    string    `json:"priority"`
	Technician  string    `json:"technician,omitempty"`
	Deadline    time.Time `json:"deadline"`
	Health      string    `json:"health"`
}

// Backlog lists the open work orders of a site, most urgent first.
func (s *Service) Backlog(siteID string, now time.Time) ([]BacklogRow, error) {
	site, err := s.store.Site(siteID)
	if err != nil {
		return nil, fmt.Errorf("backlog: site %s: %w", siteID, err)
	}
	calendar := sla.NewCalendar(s.store.ListHolidays())
	orders := s.store.ListWorkOrders(store.WorkOrderFilter{SiteID: siteID, OpenOnly: true})

	rows := make([]BacklogRow, 0, len(orders))
	for _, wo := range orders {
		assessment, err := s.policy.Evaluate(calendar, site, wo, now)
		if err != nil {
			return nil, fmt.Errorf("backlog: work order %s: %w", wo.ID, err)
		}
		rows = append(rows, BacklogRow{
			WorkOrderID: wo.ID,
			Title:       wo.Title,
			Status:      string(wo.Status),
			Priority:    string(wo.Priority),
			Technician:  wo.Technician,
			Deadline:    assessment.Deadline,
			Health:      string(assessment.Health),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Deadline.Equal(rows[j].Deadline) {
			return rows[i].WorkOrderID < rows[j].WorkOrderID
		}
		return rows[i].Deadline.Before(rows[j].Deadline)
	})
	return rows, nil
}

// DigestEntry describes one requested work order.
type DigestEntry struct {
	WorkOrderID string `json:"work_order_id"`
	Status      string `json:"status"`
	Priority    string `json:"priority"`
	Technician  string `json:"technician,omitempty"`
}

// Digest is the result of a per identifier report request.
type Digest struct {
	Entries []DigestEntry `json:"entries"`
	// Missing lists the requested identifiers that no longer exist. Stale
	// identifiers are expected in hand written report requests and must not
	// abort the digest.
	Missing []string `json:"missing"`
}

// Digest reports the state of the requested work orders.
//
// Identifiers that no longer exist are collected in Missing; any other lookup
// failure aborts the digest.
func (s *Service) Digest(ids []string) (Digest, error) {
	digest := Digest{Entries: []DigestEntry{}, Missing: []string{}}
	for _, id := range ids {
		wo, err := s.orders.Get(id)
		if err != nil {
			if errors.Is(err, errs.ErrNotFound) {
				digest.Missing = append(digest.Missing, id)
				continue
			}
			return Digest{}, fmt.Errorf("digest: %w", err)
		}
		digest.Entries = append(digest.Entries, DigestEntry{
			WorkOrderID: wo.ID,
			Status:      string(wo.Status),
			Priority:    string(wo.Priority),
			Technician:  wo.Technician,
		})
	}
	sort.Slice(digest.Entries, func(i, j int) bool {
		return digest.Entries[i].WorkOrderID < digest.Entries[j].WorkOrderID
	})
	sort.Strings(digest.Missing)
	return digest, nil
}

// TechnicianLoad counts the open work orders assigned to each technician.
func (s *Service) TechnicianLoad() map[string]int {
	load := map[string]int{}
	for _, wo := range s.store.ListWorkOrders(store.WorkOrderFilter{OpenOnly: true}) {
		if wo.Technician == "" {
			load["unassigned"]++
			continue
		}
		load[wo.Technician]++
	}
	return load
}
