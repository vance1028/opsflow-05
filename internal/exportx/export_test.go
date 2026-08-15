package exportx_test

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"opsflow/internal/errs"
	"opsflow/internal/exportx"
	"opsflow/internal/model"
	"opsflow/internal/report"
)

var exportNow = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

func demoOrders() []*model.WorkOrder {
	first := model.NewWorkOrder("WO-1", "replace filter", "SITE-A", "AST-1", model.PriorityHigh, exportNow)
	first.Status = model.StatusInProgress
	first.Technician = "TECH-1"
	first.ScheduledAt = exportNow
	first.BlockedMinutes = 30
	first.Labels["zone"] = "b"
	first.Labels["crew"] = "alpha"

	second := model.NewWorkOrder("WO-2", "check pump", "SITE-B", "", model.PriorityLow, exportNow)
	return []*model.WorkOrder{first, second}
}

func TestParseFormat(t *testing.T) {
	for _, name := range []string{"csv", "json"} {
		if _, err := exportx.ParseFormat(name); err != nil {
			t.Fatalf("parse %q: %v", name, err)
		}
	}
	if _, err := exportx.ParseFormat("xlsx"); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("parse xlsx: err = %v, want invalid", err)
	}
}

func TestWriteWorkOrdersCSV(t *testing.T) {
	var buf bytes.Buffer
	if err := exportx.WriteWorkOrders(&buf, exportx.FormatCSV, demoOrders()); err != nil {
		t.Fatalf("write: %v", err)
	}

	rows, err := csv.NewReader(strings.NewReader(buf.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want header plus two orders", len(rows))
	}
	if rows[0][0] != "id" || rows[0][9] != "labels" {
		t.Fatalf("header = %v", rows[0])
	}
	if rows[1][0] != "WO-1" || rows[1][5] != "in_progress" || rows[1][8] != "30" {
		t.Fatalf("first row = %v", rows[1])
	}
	if rows[1][9] != "crew=alpha;zone=b" {
		t.Fatalf("labels = %q, want the sorted label list", rows[1][9])
	}
	if rows[2][7] != "" {
		t.Fatalf("unscheduled order must have an empty schedule, got %q", rows[2][7])
	}
}

func TestWriteWorkOrdersJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := exportx.WriteWorkOrders(&buf, exportx.FormatJSON, demoOrders()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !strings.Contains(buf.String(), `"id": "WO-1"`) {
		t.Fatalf("json output = %s", buf.String())
	}
}

func TestWriteWorkOrdersRejectsUnknownFormat(t *testing.T) {
	var buf bytes.Buffer
	if err := exportx.WriteWorkOrders(&buf, exportx.Format("pdf"), nil); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
}

func TestWriteBacklogCSV(t *testing.T) {
	var buf bytes.Buffer
	rows := []report.BacklogRow{{
		WorkOrderID: "WO-1",
		Title:       "replace filter",
		Status:      "dispatched",
		Priority:    "high",
		Technician:  "TECH-1",
		Deadline:    exportNow.Add(8 * time.Hour),
		Health:      "on_track",
	}}
	if err := exportx.WriteBacklog(&buf, exportx.FormatCSV, rows); err != nil {
		t.Fatalf("write: %v", err)
	}
	parsed, err := csv.NewReader(strings.NewReader(buf.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(parsed) != 2 || parsed[1][6] != "on_track" {
		t.Fatalf("rows = %v", parsed)
	}
	if parsed[1][5] != "2026-06-17T17:00:00Z" {
		t.Fatalf("deadline = %q", parsed[1][5])
	}
}

func TestWriteSummaryCSVIsSorted(t *testing.T) {
	var buf bytes.Buffer
	summary := report.Summary{
		TotalOrders:   3,
		OpenOrders:    2,
		BlockedOrders: 1,
		ByStatus:      map[string]int{"blocked": 1, "draft": 1, "completed": 1},
	}
	if err := exportx.WriteSummary(&buf, exportx.FormatCSV, summary); err != nil {
		t.Fatalf("write: %v", err)
	}
	parsed, err := csv.NewReader(strings.NewReader(buf.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if parsed[0][0] != "metric" {
		t.Fatalf("header = %v", parsed[0])
	}
	previous := ""
	for _, row := range parsed[1:] {
		if row[0] < previous {
			t.Fatalf("rows are not sorted: %q after %q", row[0], previous)
		}
		previous = row[0]
	}
	if !strings.Contains(buf.String(), "status:blocked,1") {
		t.Fatalf("summary csv = %s", buf.String())
	}
}

func TestToFileCreatesParentDirectories(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "orders.csv")

	if err := exportx.ToFile(path, func(w io.Writer) error {
		_, err := w.Write([]byte("id\nWO-1\n"))
		return err
	}); err != nil {
		t.Fatalf("to file: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(raw) != "id\nWO-1\n" {
		t.Fatalf("file content = %q", string(raw))
	}
}

func TestToFileReportsRenderFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orders.csv")
	sentinel := errors.New("render failed")

	if err := exportx.ToFile(path, func(io.Writer) error {
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the render failure", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the file must still be created and closed: %v", err)
	}
}

func TestToFileRejectsEmptyPath(t *testing.T) {
	if err := exportx.ToFile("", func(io.Writer) error { return nil }); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
}
