package inventory_test

import (
	"errors"
	"reflect"
	"testing"

	"opsflow/internal/errs"
	"opsflow/internal/inventory"
	"opsflow/internal/model"
	"opsflow/internal/store"
)

func newStockStore(t *testing.T) *store.Store {
	t.Helper()
	st := store.New()
	if err := st.PutSite(model.Site{ID: "SITE-A", OpenHour: 8, ShutHour: 18, Warehouse: "WH-A"}); err != nil {
		t.Fatalf("put site: %v", err)
	}
	parts := []model.Part{
		{SKU: "P-AAA", Name: "aaa", Warehouse: "WH-A", OnHand: 10},
		{SKU: "P-BBB", Name: "bbb", Warehouse: "WH-A", OnHand: 4},
		{SKU: "P-CCC", Name: "ccc", Warehouse: "WH-A", OnHand: 0},
	}
	for _, part := range parts {
		if err := st.PutPart(part); err != nil {
			t.Fatalf("put part %s: %v", part.SKU, err)
		}
	}
	return st
}

func TestMergeLinesCollapsesAndSorts(t *testing.T) {
	got := inventory.MergeLines([]model.PartLine{
		{SKU: "P-BBB", Qty: 1},
		{SKU: "P-AAA", Qty: 2},
		{SKU: "P-BBB", Qty: 3},
		{SKU: "", Qty: 5},
		{SKU: "P-CCC", Qty: 0},
	})
	want := []model.PartLine{
		{SKU: "P-AAA", Qty: 2},
		{SKU: "P-BBB", Qty: 4},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged = %+v, want %+v", got, want)
	}
}

func TestReserveBooksStockAndIsAllOrNothing(t *testing.T) {
	st := newStockStore(t)
	svc := inventory.New(st)

	if err := svc.Reserve("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 3}, {SKU: "P-BBB", Qty: 4}}); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	assertAvailable(t, st, "P-AAA", 7)
	assertAvailable(t, st, "P-BBB", 0)

	err := svc.Reserve("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 1}, {SKU: "P-BBB", Qty: 1}})
	if !errors.Is(err, errs.ErrInsufficientStock) {
		t.Fatalf("reserve beyond stock: err = %v, want insufficient stock", err)
	}
	// The rejected reservation must not have touched the available stock.
	assertAvailable(t, st, "P-AAA", 7)
	assertAvailable(t, st, "P-BBB", 0)
}

func TestReleaseGivesStockBack(t *testing.T) {
	st := newStockStore(t)
	svc := inventory.New(st)

	if err := svc.Reserve("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 5}}); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if err := svc.Release("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 5}}); err != nil {
		t.Fatalf("release: %v", err)
	}
	assertAvailable(t, st, "P-AAA", 10)

	// Releasing more than reserved must not create negative reservations.
	if err := svc.Release("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 3}}); err != nil {
		t.Fatalf("release: %v", err)
	}
	assertAvailable(t, st, "P-AAA", 10)
}

func TestConsumeWithdrawsStock(t *testing.T) {
	st := newStockStore(t)
	svc := inventory.New(st)

	if err := svc.Reserve("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 2}}); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if err := svc.Consume("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 2}}); err != nil {
		t.Fatalf("consume: %v", err)
	}
	part, err := st.Part("WH-A", "P-AAA")
	if err != nil {
		t.Fatalf("part: %v", err)
	}
	if part.OnHand != 8 || part.Reserved != 0 {
		t.Fatalf("part = %+v, want on hand 8 and reserved 0", part)
	}

	err = svc.Consume("WH-A", []model.PartLine{{SKU: "P-AAA", Qty: 100}})
	if !errors.Is(err, errs.ErrInsufficientStock) {
		t.Fatalf("consume beyond stock: err = %v, want insufficient stock", err)
	}
}

func TestShortagesListsUnservableLines(t *testing.T) {
	st := newStockStore(t)
	svc := inventory.New(st)

	shortages, err := svc.Shortages("WH-A", []model.PartLine{
		{SKU: "P-AAA", Qty: 1},
		{SKU: "P-BBB", Qty: 9},
		{SKU: "P-CCC", Qty: 1},
	})
	if err != nil {
		t.Fatalf("shortages: %v", err)
	}
	want := []inventory.Shortage{
		{SKU: "P-BBB", Warehouse: "WH-A", Requested: 9, Available: 4},
		{SKU: "P-CCC", Warehouse: "WH-A", Requested: 1, Available: 0},
	}
	if !reflect.DeepEqual(shortages, want) {
		t.Fatalf("shortages = %+v, want %+v", shortages, want)
	}

	if _, err := svc.Shortages("WH-A", []model.PartLine{{SKU: "P-NOPE", Qty: 1}}); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("shortages for unknown sku: err = %v, want not found", err)
	}
}

func TestReserveForWorkOrderUsesTheSiteWarehouse(t *testing.T) {
	st := newStockStore(t)
	svc := inventory.New(st)

	wo := model.NewWorkOrder("WO-A", "job", "SITE-A", "", model.PriorityNormal, pickBase)
	wo.Parts = []model.PartLine{{SKU: "P-AAA", Qty: 4}}
	if err := st.PutWorkOrder(wo); err != nil {
		t.Fatalf("put work order: %v", err)
	}

	if err := svc.ReserveForWorkOrder("WO-A"); err != nil {
		t.Fatalf("reserve for work order: %v", err)
	}
	assertAvailable(t, st, "P-AAA", 6)

	if err := svc.ReserveForWorkOrder("WO-ZZ"); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("reserve for unknown work order: err = %v, want not found", err)
	}
}

func TestStockReportListsWarehouse(t *testing.T) {
	st := newStockStore(t)
	svc := inventory.New(st)

	rows := svc.StockReport("WH-A")
	if len(rows) != 3 {
		t.Fatalf("stock rows = %d, want 3", len(rows))
	}
	if rows[0].SKU != "P-AAA" {
		t.Fatalf("first row = %q, want P-AAA", rows[0].SKU)
	}
	if len(svc.StockReport("WH-NOPE")) != 0 {
		t.Fatal("unknown warehouse: want no rows")
	}
}

func assertAvailable(t *testing.T, st *store.Store, sku string, want int) {
	t.Helper()
	part, err := st.Part("WH-A", sku)
	if err != nil {
		t.Fatalf("part %s: %v", sku, err)
	}
	if got := part.Available(); got != want {
		t.Fatalf("available %s = %d, want %d", sku, got, want)
	}
}
