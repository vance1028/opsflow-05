// Package inventory reserves spare parts and builds warehouse pick lists.
//
// A pick list always starts with the consumables the van carries for the whole
// route and then adds the parts of one work order.
package inventory

import (
	"fmt"
	"sort"

	"opsflow/internal/errs"
	"opsflow/internal/model"
	"opsflow/internal/store"
)

// Route is one van run that serves several work orders from one warehouse.
type Route struct {
	ID        string           `json:"id"`
	Warehouse string           `json:"warehouse"`
	Staging   []model.PartLine `json:"staging,omitempty"`
}

// PickList is what the warehouse hands over for a single work order.
type PickList struct {
	RouteID     string           `json:"route_id"`
	WorkOrderID string           `json:"work_order_id"`
	Warehouse   string           `json:"warehouse"`
	Lines       []model.PartLine `json:"lines"`
}

// TotalQty returns the number of pieces on the pick list.
func (p PickList) TotalQty() int {
	total := 0
	for _, line := range p.Lines {
		total += line.Qty
	}
	return total
}

// Shortage reports a line the warehouse cannot fully serve.
type Shortage struct {
	SKU       string `json:"sku"`
	Warehouse string `json:"warehouse"`
	Requested int    `json:"requested"`
	Available int    `json:"available"`
}

// Service implements the spare part use cases.
type Service struct {
	store *store.Store
}

// New builds an inventory service.
func New(st *store.Store) *Service {
	return &Service{store: st}
}

// MergeLines collapses repeated SKUs and returns the lines sorted by SKU.
func MergeLines(lines []model.PartLine) []model.PartLine {
	totals := make(map[string]int, len(lines))
	order := make([]string, 0, len(lines))
	for _, line := range lines {
		if line.SKU == "" || line.Qty == 0 {
			continue
		}
		if _, seen := totals[line.SKU]; !seen {
			order = append(order, line.SKU)
		}
		totals[line.SKU] += line.Qty
	}
	sort.Strings(order)
	out := make([]model.PartLine, 0, len(order))
	for _, sku := range order {
		out = append(out, model.PartLine{SKU: sku, Qty: totals[sku]})
	}
	return out
}

// stagingLines returns the shared consumables of a route.
//
// The slice is allocated with room for the largest per work order pick list so
// that building a pick list does not have to grow it again.
func stagingLines(route Route, maxOrderLines int) []model.PartLine {
	lines := make([]model.PartLine, 0, len(route.Staging)+maxOrderLines)
	lines = append(lines, MergeLines(route.Staging)...)
	return lines
}

// PlanRoute builds one pick list per work order of the route.
//
// Every pick list contains the shared staging lines of the route followed by
// the merged part lines of that single work order. Pick lists are independent
// of each other: changing one must never change another.
func (s *Service) PlanRoute(route Route, workOrderIDs []string) ([]PickList, error) {
	if route.Warehouse == "" {
		return nil, fmt.Errorf("plan route %s: warehouse is required: %w", route.ID, errs.ErrInvalid)
	}
	orders := make([]*model.WorkOrder, 0, len(workOrderIDs))
	maxOrderLines := 0
	for _, id := range workOrderIDs {
		wo, err := s.store.WorkOrder(id)
		if err != nil {
			return nil, fmt.Errorf("plan route %s: work order %s: %w", route.ID, id, err)
		}
		if n := len(MergeLines(wo.Parts)); n > maxOrderLines {
			maxOrderLines = n
		}
		orders = append(orders, wo)
	}

	base := stagingLines(route, maxOrderLines)
	lists := make([]PickList, 0, len(orders))
	for _, wo := range orders {
		extra := MergeLines(wo.Parts)
		lines := make([]model.PartLine, 0, len(base)+len(extra))
		lines = append(lines, base...)
		lines = append(lines, extra...)
		lists = append(lists, PickList{
			RouteID:     route.ID,
			WorkOrderID: wo.ID,
			Warehouse:   route.Warehouse,
			Lines:       lines,
		})
	}
	return lists, nil
}

// Shortages reports the lines the warehouse cannot fully serve right now.
func (s *Service) Shortages(warehouse string, lines []model.PartLine) ([]Shortage, error) {
	out := make([]Shortage, 0)
	for _, line := range MergeLines(lines) {
		part, err := s.store.Part(warehouse, line.SKU)
		if err != nil {
			return nil, fmt.Errorf("shortage check %s/%s: %w", warehouse, line.SKU, err)
		}
		if part.Available() < line.Qty {
			out = append(out, Shortage{
				SKU:       line.SKU,
				Warehouse: warehouse,
				Requested: line.Qty,
				Available: part.Available(),
			})
		}
	}
	return out, nil
}

// Reserve books every requested line in the warehouse.
//
// The reservation is checked as a whole first, so a request that cannot be
// served completely leaves the stock untouched.
func (s *Service) Reserve(warehouse string, lines []model.PartLine) error {
	merged := MergeLines(lines)
	shortages, err := s.Shortages(warehouse, merged)
	if err != nil {
		return err
	}
	if len(shortages) > 0 {
		return fmt.Errorf("reserve in %s: %d line(s) short (%s): %w",
			warehouse, len(shortages), shortages[0].SKU, errs.ErrInsufficientStock)
	}
	for _, line := range merged {
		qty := line.Qty
		if err := s.store.UpdatePart(warehouse, line.SKU, func(p *model.Part) error {
			p.Reserved += qty
			return nil
		}); err != nil {
			return fmt.Errorf("reserve %s/%s: %w", warehouse, line.SKU, err)
		}
	}
	return nil
}

// Release gives reserved stock back to the warehouse.
func (s *Service) Release(warehouse string, lines []model.PartLine) error {
	for _, line := range MergeLines(lines) {
		qty := line.Qty
		if err := s.store.UpdatePart(warehouse, line.SKU, func(p *model.Part) error {
			p.Reserved -= qty
			if p.Reserved < 0 {
				p.Reserved = 0
			}
			return nil
		}); err != nil {
			return fmt.Errorf("release %s/%s: %w", warehouse, line.SKU, err)
		}
	}
	return nil
}

// Consume turns a reservation into an actual stock withdrawal.
func (s *Service) Consume(warehouse string, lines []model.PartLine) error {
	for _, line := range MergeLines(lines) {
		qty := line.Qty
		if err := s.store.UpdatePart(warehouse, line.SKU, func(p *model.Part) error {
			if p.OnHand < qty {
				return fmt.Errorf("consume %s/%s: on hand %d, requested %d: %w",
					warehouse, line.SKU, p.OnHand, qty, errs.ErrInsufficientStock)
			}
			p.OnHand -= qty
			if p.Reserved >= qty {
				p.Reserved -= qty
			} else {
				p.Reserved = 0
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// ReserveForWorkOrder books the parts of a work order in the warehouse that
// serves its site.
func (s *Service) ReserveForWorkOrder(id string) error {
	wo, err := s.store.WorkOrder(id)
	if err != nil {
		return fmt.Errorf("reserve for work order %s: %w", id, err)
	}
	site, err := s.store.Site(wo.SiteID)
	if err != nil {
		return fmt.Errorf("reserve for work order %s: site %s: %w", id, wo.SiteID, err)
	}
	if len(wo.Parts) == 0 {
		return nil
	}
	return s.Reserve(site.Warehouse, wo.Parts)
}

// StockReport lists the stock levels of a warehouse.
func (s *Service) StockReport(warehouse string) []model.Part {
	return s.store.ListParts(warehouse)
}
