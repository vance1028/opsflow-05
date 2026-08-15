// Package store is the in-memory persistence layer of opsflow.
//
// Reads hand out clones so callers cannot mutate stored aggregates by
// accident; writes go through Update, which applies a mutator while the store
// lock is held.
package store

import (
	"fmt"
	"sort"
	"sync"

	"opsflow/internal/errs"
	"opsflow/internal/model"
)

// Store keeps every opsflow aggregate in memory.
type Store struct {
	mu          sync.RWMutex
	workOrders  map[string]*model.WorkOrder
	sites       map[string]*model.Site
	assets      map[string]*model.Asset
	parts       map[string]*model.Part
	technicians map[string]*model.Technician
	holidays    map[string]model.Holiday
	seq         int
}

// New returns an empty store.
func New() *Store {
	return &Store{
		workOrders:  map[string]*model.WorkOrder{},
		sites:       map[string]*model.Site{},
		assets:      map[string]*model.Asset{},
		parts:       map[string]*model.Part{},
		technicians: map[string]*model.Technician{},
		holidays:    map[string]model.Holiday{},
	}
}

// NextWorkOrderID hands out the next sequential work order identifier.
func (s *Store) NextWorkOrderID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return fmt.Sprintf("WO-%04d", s.seq)
}

// PutWorkOrder stores wo, overwriting any previous revision.
func (s *Store) PutWorkOrder(wo *model.WorkOrder) error {
	if wo == nil || wo.ID == "" {
		return fmt.Errorf("put work order: %w", errs.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workOrders[wo.ID] = wo.Clone()
	return nil
}

// CreateWorkOrder stores wo and fails when the identifier is already taken.
func (s *Store) CreateWorkOrder(wo *model.WorkOrder) error {
	if wo == nil || wo.ID == "" {
		return fmt.Errorf("create work order: %w", errs.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.workOrders[wo.ID]; ok {
		return fmt.Errorf("create work order %s: %w", wo.ID, errs.ErrConflict)
	}
	s.workOrders[wo.ID] = wo.Clone()
	return nil
}

// WorkOrder returns a clone of the stored work order.
func (s *Store) WorkOrder(id string) (*model.WorkOrder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	wo, ok := s.workOrders[id]
	if !ok {
		return nil, errs.ErrNotFound
	}
	return wo.Clone(), nil
}

// UpdateWorkOrder applies mutate to the stored work order under the write lock.
func (s *Store) UpdateWorkOrder(id string, mutate func(*model.WorkOrder) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	wo, ok := s.workOrders[id]
	if !ok {
		return errs.ErrNotFound
	}
	return mutate(wo)
}

// DeleteWorkOrder removes the work order.
func (s *Store) DeleteWorkOrder(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.workOrders[id]; !ok {
		return errs.ErrNotFound
	}
	delete(s.workOrders, id)
	return nil
}

// WorkOrderFilter narrows a work order listing.
type WorkOrderFilter struct {
	SiteID   string
	Status   model.Status
	Priority model.Priority
	OpenOnly bool
}

func (f WorkOrderFilter) matches(wo *model.WorkOrder) bool {
	if f.SiteID != "" && wo.SiteID != f.SiteID {
		return false
	}
	if f.Status != "" && wo.Status != f.Status {
		return false
	}
	if f.Priority != "" && wo.Priority != f.Priority {
		return false
	}
	if f.OpenOnly && !wo.Status.Open() {
		return false
	}
	return true
}

// ListWorkOrders returns matching work orders sorted by identifier.
func (s *Store) ListWorkOrders(filter WorkOrderFilter) []*model.WorkOrder {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.WorkOrder, 0, len(s.workOrders))
	for _, wo := range s.workOrders {
		if filter.matches(wo) {
			out = append(out, wo.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// CountWorkOrders returns how many work orders match filter.
func (s *Store) CountWorkOrders(filter WorkOrderFilter) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, wo := range s.workOrders {
		if filter.matches(wo) {
			n++
		}
	}
	return n
}

// PutSite stores a site.
func (s *Store) PutSite(site model.Site) error {
	if site.ID == "" {
		return fmt.Errorf("put site: %w", errs.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := site
	s.sites[site.ID] = &copied
	return nil
}

// Site returns the stored site.
func (s *Store) Site(id string) (model.Site, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	site, ok := s.sites[id]
	if !ok {
		return model.Site{}, errs.ErrNotFound
	}
	return *site, nil
}

// ListSites returns every site sorted by identifier.
func (s *Store) ListSites() []model.Site {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Site, 0, len(s.sites))
	for _, site := range s.sites {
		out = append(out, *site)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// PutAsset stores an asset.
func (s *Store) PutAsset(asset model.Asset) error {
	if asset.ID == "" {
		return fmt.Errorf("put asset: %w", errs.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := asset
	s.assets[asset.ID] = &copied
	return nil
}

// Asset returns the stored asset.
func (s *Store) Asset(id string) (model.Asset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	asset, ok := s.assets[id]
	if !ok {
		return model.Asset{}, errs.ErrNotFound
	}
	return *asset, nil
}

// ListAssets returns every asset sorted by identifier.
func (s *Store) ListAssets() []model.Asset {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Asset, 0, len(s.assets))
	for _, asset := range s.assets {
		out = append(out, *asset)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// PutPart stores a spare part row.
func (s *Store) PutPart(part model.Part) error {
	if part.SKU == "" {
		return fmt.Errorf("put part: %w", errs.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := part
	s.parts[partKey(part.Warehouse, part.SKU)] = &copied
	return nil
}

// Part returns the spare part row of a warehouse.
func (s *Store) Part(warehouse, sku string) (*model.Part, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	part, ok := s.parts[partKey(warehouse, sku)]
	if !ok {
		return nil, errs.ErrNotFound
	}
	return part.Clone(), nil
}

// UpdatePart applies mutate to a stored spare part row.
func (s *Store) UpdatePart(warehouse, sku string, mutate func(*model.Part) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	part, ok := s.parts[partKey(warehouse, sku)]
	if !ok {
		return errs.ErrNotFound
	}
	return mutate(part)
}

// ListParts returns every part of a warehouse sorted by SKU. An empty
// warehouse returns the parts of all warehouses.
func (s *Store) ListParts(warehouse string) []model.Part {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Part, 0, len(s.parts))
	for _, part := range s.parts {
		if warehouse != "" && part.Warehouse != warehouse {
			continue
		}
		out = append(out, *part)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Warehouse != out[j].Warehouse {
			return out[i].Warehouse < out[j].Warehouse
		}
		return out[i].SKU < out[j].SKU
	})
	return out
}

// PutTechnician stores a technician.
func (s *Store) PutTechnician(tech model.Technician) error {
	if tech.ID == "" {
		return fmt.Errorf("put technician: %w", errs.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := tech
	s.technicians[tech.ID] = &copied
	return nil
}

// Technician returns the stored technician.
func (s *Store) Technician(id string) (model.Technician, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tech, ok := s.technicians[id]
	if !ok {
		return model.Technician{}, errs.ErrNotFound
	}
	return *tech, nil
}

// ListTechnicians returns every technician sorted by identifier.
func (s *Store) ListTechnicians() []model.Technician {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Technician, 0, len(s.technicians))
	for _, tech := range s.technicians {
		out = append(out, *tech)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// PutHoliday registers a calendar exception.
func (s *Store) PutHoliday(h model.Holiday) error {
	if h.Date == "" {
		return fmt.Errorf("put holiday: %w", errs.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holidays[h.Date] = h
	return nil
}

// Holiday returns the calendar exception registered for date.
func (s *Store) Holiday(date string) (model.Holiday, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.holidays[date]
	if !ok {
		return model.Holiday{}, errs.ErrNotFound
	}
	return h, nil
}

// ListHolidays returns every calendar exception sorted by date.
func (s *Store) ListHolidays() []model.Holiday {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Holiday, 0, len(s.holidays))
	for _, h := range s.holidays {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

func partKey(warehouse, sku string) string {
	return warehouse + "|" + sku
}
