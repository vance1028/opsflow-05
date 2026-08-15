package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"opsflow/internal/errs"
)

func runCLI(t *testing.T, args ...string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := run(args, &buf); err != nil {
		t.Fatalf("run %v: %v", args, err)
	}
	return buf.String()
}

func TestUsageWithoutArguments(t *testing.T) {
	out := runCLI(t)
	if !strings.Contains(out, "opsflow <command>") {
		t.Fatalf("usage output = %q", out)
	}
}

func TestVersionCommand(t *testing.T) {
	if out := runCLI(t, "version"); !strings.HasPrefix(out, "opsflow ") {
		t.Fatalf("version output = %q", out)
	}
}

func TestUnknownCommandIsRejected(t *testing.T) {
	var buf bytes.Buffer
	err := run([]string{"teleport"}, &buf)
	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
	if got := exitCode(err); got != 2 {
		t.Fatalf("exit code = %d, want 2", got)
	}
}

func TestReportCommandRendersJSON(t *testing.T) {
	out := runCLI(t, "report", "-format", "json")

	var summary struct {
		TotalOrders int            `json:"total_orders"`
		ByStatus    map[string]int `json:"by_status"`
	}
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if summary.TotalOrders != 4 {
		t.Fatalf("total orders = %d, want 4", summary.TotalOrders)
	}
	if summary.ByStatus["completed"] != 1 {
		t.Fatalf("by status = %v", summary.ByStatus)
	}
}

func TestReportCommandWritesAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out", "summary.csv")
	runCLI(t, "report", "-format", "csv", "-out", path)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if !strings.HasPrefix(string(raw), "metric,value") {
		t.Fatalf("report file = %q", string(raw))
	}
}

func TestBacklogCommandRequiresASite(t *testing.T) {
	var buf bytes.Buffer
	if err := run([]string{"backlog"}, &buf); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}

	out := runCLI(t, "backlog", "-site", "SITE-NORTH", "-format", "csv")
	if !strings.Contains(out, "work_order_id") || !strings.Contains(out, "WO-0001") {
		t.Fatalf("backlog output = %q", out)
	}
}

func TestQueueCommandListsOpenOrders(t *testing.T) {
	out := runCLI(t, "queue", "-format", "csv")
	if !strings.Contains(out, "WO-0003") {
		// WO-0003 is completed and must not show up in the queue.
		t.Log("completed order correctly missing")
	} else {
		t.Fatalf("queue output must not contain completed orders: %q", out)
	}
	if !strings.Contains(out, "WO-0001") {
		t.Fatalf("queue output = %q", out)
	}
}

func TestStockCommandPrintsAvailability(t *testing.T) {
	out := runCLI(t, "stock", "-warehouse", "WH-NORTH")
	if !strings.Contains(out, "P-FILTER") || !strings.Contains(out, "available=") {
		t.Fatalf("stock output = %q", out)
	}
}

func TestDigestCommandMarksStaleIdentifiers(t *testing.T) {
	out := runCLI(t, "digest", "-orders", "WO-0001,GHOST-9")
	if !strings.Contains(out, "WO-0001") {
		t.Fatalf("digest output = %q", out)
	}
	if !strings.Contains(out, "GHOST-9\tmissing") {
		t.Fatalf("digest output must mark stale identifiers: %q", out)
	}

	var buf bytes.Buffer
	if err := run([]string{"digest"}, &buf); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
}

func TestPickListCommandPrintsSharedAndOrderLines(t *testing.T) {
	out := runCLI(t, "picklist", "-warehouse", "WH-NORTH", "-staging", "P-GLOVES:2", "-orders", "WO-0001,WO-0002")

	if !strings.Contains(out, "R-1 WO-0001") || !strings.Contains(out, "R-1 WO-0002") {
		t.Fatalf("picklist output = %q", out)
	}
	if !strings.Contains(out, "P-FILTER") {
		t.Fatalf("picklist output must contain the parts of WO-0001: %q", out)
	}
	if strings.Count(out, "P-GLOVES") != 2 {
		t.Fatalf("every pick list must carry the staging line: %q", out)
	}
}

func TestRunCommandExecutesABatch(t *testing.T) {
	out := runCLI(t, "run", "-kind", "start", "-orders", "WO-0002", "-workers", "1", "-attempts", "2")
	if !strings.Contains(out, "total=1") || !strings.Contains(out, "succeeded=1") {
		t.Fatalf("run output = %q", out)
	}
	if !strings.Contains(out, "done") {
		t.Fatalf("run output = %q", out)
	}
}

func TestRunCommandRejectsAnEmptyBatch(t *testing.T) {
	var buf bytes.Buffer
	if err := run([]string{"run", "-site", "SITE-NOPE"}, &buf); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
}

func TestExitCodeMapping(t *testing.T) {
	if got := exitCode(nil); got != 0 {
		t.Fatalf("exit code for nil = %d, want 0", got)
	}
	if got := exitCode(errors.New("boom")); got != 1 {
		t.Fatalf("exit code for a plain error = %d, want 1", got)
	}
}
