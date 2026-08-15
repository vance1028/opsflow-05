// Package seed loads a small demo data set so the CLI and the HTTP API are
// usable without an external database.
package seed

import (
	"fmt"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/store"
	"opsflow/internal/workorder"
)

// Sites returns the demo sites.
func Sites() []model.Site {
	return []model.Site{
		{ID: "SITE-NORTH", Name: "North Plant", Region: "north", OpenHour: 8, ShutHour: 18, Warehouse: "WH-NORTH"},
		{ID: "SITE-SOUTH", Name: "South Depot", Region: "south", OpenHour: 9, ShutHour: 17, Warehouse: "WH-SOUTH"},
		{ID: "SITE-EAST", Name: "East Terminal", Region: "east", OpenHour: 7, ShutHour: 19, Warehouse: "WH-NORTH"},
	}
}

// Assets returns the demo assets.
func Assets() []model.Asset {
	return []model.Asset{
		{ID: "AST-1001", SiteID: "SITE-NORTH", Model: "chiller-x200", Critical: true, Parts: []string{"P-FILTER", "P-SEAL"}},
		{ID: "AST-1002", SiteID: "SITE-NORTH", Model: "pump-a10", Critical: false, Parts: []string{"P-SEAL"}},
		{ID: "AST-2001", SiteID: "SITE-SOUTH", Model: "conveyor-c5", Critical: true, Parts: []string{"P-BELT", "P-BEARING"}},
		{ID: "AST-3001", SiteID: "SITE-EAST", Model: "crane-h4", Critical: true, Parts: []string{"P-CABLE"}},
	}
}

// Parts returns the demo warehouse stock.
func Parts() []model.Part {
	return []model.Part{
		{SKU: "P-FILTER", Name: "air filter", Warehouse: "WH-NORTH", OnHand: 40},
		{SKU: "P-SEAL", Name: "shaft seal", Warehouse: "WH-NORTH", OnHand: 25},
		{SKU: "P-CABLE", Name: "steel cable", Warehouse: "WH-NORTH", OnHand: 6},
		{SKU: "P-GLOVES", Name: "work gloves", Warehouse: "WH-NORTH", OnHand: 200},
		{SKU: "P-BELT", Name: "drive belt", Warehouse: "WH-SOUTH", OnHand: 12},
		{SKU: "P-BEARING", Name: "roller bearing", Warehouse: "WH-SOUTH", OnHand: 30},
		{SKU: "P-GLOVES", Name: "work gloves", Warehouse: "WH-SOUTH", OnHand: 150},
	}
}

// Technicians returns the demo field crew.
func Technicians() []model.Technician {
	return []model.Technician{
		{ID: "TECH-01", Name: "Ada", Region: "north", Skills: []string{"hvac", "electrical"}},
		{ID: "TECH-02", Name: "Bo", Region: "south", Skills: []string{"mechanical"}},
		{ID: "TECH-03", Name: "Cai", Region: "east", Skills: []string{"rigging", "electrical"}},
	}
}

// Holidays returns the demo calendar exceptions.
func Holidays() []model.Holiday {
	return []model.Holiday{
		{Date: "2026-01-01", Name: "new year", IsWorkday: false},
		{Date: "2026-05-01", Name: "labour day", IsWorkday: false},
		{Date: "2026-05-02", Name: "labour day", IsWorkday: false},
		{Date: "2026-05-09", Name: "make up shift", IsWorkday: true},
		{Date: "2026-10-01", Name: "national day", IsWorkday: false},
	}
}

// Load writes the demo reference data into the store.
func Load(st *store.Store) error {
	for _, site := range Sites() {
		if err := st.PutSite(site); err != nil {
			return fmt.Errorf("seed site %s: %w", site.ID, err)
		}
	}
	for _, asset := range Assets() {
		if err := st.PutAsset(asset); err != nil {
			return fmt.Errorf("seed asset %s: %w", asset.ID, err)
		}
	}
	for _, part := range Parts() {
		if err := st.PutPart(part); err != nil {
			return fmt.Errorf("seed part %s/%s: %w", part.Warehouse, part.SKU, err)
		}
	}
	for _, tech := range Technicians() {
		if err := st.PutTechnician(tech); err != nil {
			return fmt.Errorf("seed technician %s: %w", tech.ID, err)
		}
	}
	for _, holiday := range Holidays() {
		if err := st.PutHoliday(holiday); err != nil {
			return fmt.Errorf("seed holiday %s: %w", holiday.Date, err)
		}
	}
	return nil
}

// WorkOrders creates a handful of demo work orders through the service so the
// lifecycle history stays consistent.
func WorkOrders(orders *workorder.Service, base time.Time) error {
	specs := []struct {
		req      workorder.CreateRequest
		schedule time.Duration
		advance  []model.Status
		tech     string
	}{
		{
			req: workorder.CreateRequest{
				Title:    "replace chiller filter",
				SiteID:   "SITE-NORTH",
				AssetID:  "AST-1001",
				Priority: model.PriorityHigh,
				Labels:   map[string]string{"crew": "alpha"},
				Parts:    []model.PartLine{{SKU: "P-FILTER", Qty: 2}, {SKU: "P-SEAL", Qty: 1}},
			},
			schedule: 2 * time.Hour,
			advance:  []model.Status{model.StatusDispatched, model.StatusInProgress},
			tech:     "TECH-01",
		},
		{
			req: workorder.CreateRequest{
				Title:    "pump vibration check",
				SiteID:   "SITE-NORTH",
				AssetID:  "AST-1002",
				Priority: model.PriorityNormal,
				Parts:    []model.PartLine{{SKU: "P-SEAL", Qty: 2}},
			},
			schedule: 26 * time.Hour,
			advance:  []model.Status{model.StatusDispatched},
			tech:     "TECH-01",
		},
		{
			req: workorder.CreateRequest{
				Title:    "conveyor belt swap",
				SiteID:   "SITE-SOUTH",
				AssetID:  "AST-2001",
				Priority: model.PriorityCritical,
				Parts:    []model.PartLine{{SKU: "P-BELT", Qty: 1}, {SKU: "P-BEARING", Qty: 4}},
			},
			schedule: time.Hour,
			advance:  []model.Status{model.StatusDispatched, model.StatusInProgress, model.StatusCompleted},
			tech:     "TECH-02",
		},
		{
			req: workorder.CreateRequest{
				Title:    "crane cable inspection",
				SiteID:   "SITE-EAST",
				AssetID:  "AST-3001",
				Priority: model.PriorityLow,
				Parts:    []model.PartLine{{SKU: "P-CABLE", Qty: 1}},
			},
			schedule: 50 * time.Hour,
			tech:     "TECH-03",
		},
	}

	for _, spec := range specs {
		wo, err := orders.Create(spec.req)
		if err != nil {
			return fmt.Errorf("seed work order %q: %w", spec.req.Title, err)
		}
		if _, err := orders.Schedule(wo.ID, base.Add(spec.schedule)); err != nil {
			return fmt.Errorf("seed schedule %s: %w", wo.ID, err)
		}
		if spec.tech != "" {
			if _, err := orders.Assign(wo.ID, spec.tech); err != nil {
				return fmt.Errorf("seed assign %s: %w", wo.ID, err)
			}
		}
		for _, status := range spec.advance {
			if _, err := orders.Transition(wo.ID, status, "seed"); err != nil {
				return fmt.Errorf("seed transition %s -> %s: %w", wo.ID, status, err)
			}
		}
	}
	return nil
}
