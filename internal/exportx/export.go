// Package exportx renders opsflow reports as CSV or JSON.
package exportx

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"opsflow/internal/errs"
	"opsflow/internal/model"
	"opsflow/internal/report"
)

// Format is an output encoding.
type Format string

// Supported output formats.
const (
	FormatCSV  Format = "csv"
	FormatJSON Format = "json"
)

// ParseFormat validates a format name.
func ParseFormat(name string) (Format, error) {
	switch Format(name) {
	case FormatCSV:
		return FormatCSV, nil
	case FormatJSON:
		return FormatJSON, nil
	default:
		return "", fmt.Errorf("export: unknown format %q: %w", name, errs.ErrInvalid)
	}
}

var workOrderHeader = []string{
	"id", "title", "site_id", "asset_id", "priority", "status",
	"technician", "scheduled_at", "blocked_minutes", "labels",
}

// WriteWorkOrders renders work orders in the requested format.
func WriteWorkOrders(w io.Writer, format Format, orders []*model.WorkOrder) error {
	switch format {
	case FormatJSON:
		return writeJSON(w, orders)
	case FormatCSV:
		return writeWorkOrderCSV(w, orders)
	default:
		return fmt.Errorf("export work orders: unsupported format %q: %w", format, errs.ErrInvalid)
	}
}

func writeWorkOrderCSV(w io.Writer, orders []*model.WorkOrder) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(workOrderHeader); err != nil {
		return fmt.Errorf("export work orders: header: %w", err)
	}
	for _, wo := range orders {
		if err := cw.Write([]string{
			wo.ID,
			wo.Title,
			wo.SiteID,
			wo.AssetID,
			string(wo.Priority),
			string(wo.Status),
			wo.Technician,
			formatTime(wo.ScheduledAt),
			strconv.Itoa(wo.BlockedMinutes),
			formatLabels(wo),
		}); err != nil {
			return fmt.Errorf("export work order %s: %w", wo.ID, err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("export work orders: flush: %w", err)
	}
	return nil
}

var backlogHeader = []string{
	"work_order_id", "title", "status", "priority", "technician", "deadline", "health",
}

// WriteBacklog renders backlog rows in the requested format.
func WriteBacklog(w io.Writer, format Format, rows []report.BacklogRow) error {
	switch format {
	case FormatJSON:
		return writeJSON(w, rows)
	case FormatCSV:
		cw := csv.NewWriter(w)
		if err := cw.Write(backlogHeader); err != nil {
			return fmt.Errorf("export backlog: header: %w", err)
		}
		for _, row := range rows {
			if err := cw.Write([]string{
				row.WorkOrderID,
				row.Title,
				row.Status,
				row.Priority,
				row.Technician,
				formatTime(row.Deadline),
				row.Health,
			}); err != nil {
				return fmt.Errorf("export backlog %s: %w", row.WorkOrderID, err)
			}
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return fmt.Errorf("export backlog: flush: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("export backlog: unsupported format %q: %w", format, errs.ErrInvalid)
	}
}

// WriteSummary renders a fleet summary in the requested format.
func WriteSummary(w io.Writer, format Format, summary report.Summary) error {
	switch format {
	case FormatJSON:
		return writeJSON(w, summary)
	case FormatCSV:
		cw := csv.NewWriter(w)
		if err := cw.Write([]string{"metric", "value"}); err != nil {
			return fmt.Errorf("export summary: header: %w", err)
		}
		rows := [][]string{
			{"total_orders", strconv.Itoa(summary.TotalOrders)},
			{"open_orders", strconv.Itoa(summary.OpenOrders)},
			{"blocked_orders", strconv.Itoa(summary.BlockedOrders)},
			{"breached_orders", strconv.Itoa(summary.BreachedOrders)},
			{"at_risk_orders", strconv.Itoa(summary.AtRiskOrders)},
			{"avg_completion_minutes", strconv.Itoa(summary.AvgCompletionMinutes)},
			{"paused_minutes", strconv.Itoa(summary.PausedMinutes)},
		}
		for status, count := range summary.ByStatus {
			rows = append(rows, []string{"status:" + status, strconv.Itoa(count)})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
		for _, row := range rows {
			if err := cw.Write(row); err != nil {
				return fmt.Errorf("export summary: %w", err)
			}
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return fmt.Errorf("export summary: flush: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("export summary: unsupported format %q: %w", format, errs.ErrInvalid)
	}
}

// ToFile writes the payload rendered by render into path, creating parent
// directories when needed. The file handle is always closed, and a failing
// close is reported.
func ToFile(path string, render func(io.Writer) error) (err error) {
	if path == "" {
		return fmt.Errorf("export: path is required: %w", errs.ErrInvalid)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			return fmt.Errorf("export: create %s: %w", dir, mkErr)
		}
	}
	file, openErr := os.Create(path)
	if openErr != nil {
		return fmt.Errorf("export: create %s: %w", path, openErr)
	}
	defer func() {
		closeErr := file.Close()
		if err == nil && closeErr != nil {
			err = fmt.Errorf("export: close %s: %w", path, closeErr)
		}
	}()
	if renderErr := render(file); renderErr != nil {
		return renderErr
	}
	return nil
}

func writeJSON(w io.Writer, payload any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(payload); err != nil {
		return fmt.Errorf("export: encode json: %w", err)
	}
	return nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func formatLabels(wo *model.WorkOrder) string {
	keys := wo.LabelKeys()
	out := ""
	for i, key := range keys {
		if i > 0 {
			out += ";"
		}
		out += key + "=" + wo.Labels[key]
	}
	return out
}
