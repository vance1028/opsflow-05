// Command opsflow is the field maintenance operations backend.
//
// It ships an HTTP API and a set of batch subcommands on top of an in-memory
// store that is preloaded with demo reference data.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"opsflow/internal/api"
	"opsflow/internal/dispatch"
	"opsflow/internal/errs"
	"opsflow/internal/exportx"
	"opsflow/internal/inventory"
	"opsflow/internal/model"
	"opsflow/internal/report"
	"opsflow/internal/runner"
	"opsflow/internal/seed"
	"opsflow/internal/sla"
	"opsflow/internal/store"
	"opsflow/internal/workorder"
)

// version is the build identity reported by the version subcommand.
const version = "opsflow 0.4.0"

const usage = `opsflow - field maintenance operations backend

usage: opsflow <command> [flags]

commands:
  serve      run the HTTP API
  report     print the fleet wide summary
  backlog    print the open work orders of one site
  queue      print the dispatch queue of one site
  picklist   build the warehouse pick lists of a route
  digest     print the state of the given work order ids
  stock      print warehouse stock levels
  run        execute a batch of lifecycle jobs
  version    print the build identity
`

// app bundles everything a subcommand needs.
type app struct {
	store     *store.Store
	orders    *workorder.Service
	inventory *inventory.Service
	report    *report.Service
	now       func() time.Time
	out       io.Writer
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "opsflow:", err)
		os.Exit(exitCode(err))
	}
}

// exitCode maps an error onto a process exit code.
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return 3
	case errors.Is(err, errs.ErrInvalid):
		return 2
	default:
		return 1
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return nil
	}

	command, rest := args[0], args[1:]
	if command == "version" {
		fmt.Fprintln(out, version)
		return nil
	}
	if command == "help" || command == "-h" || command == "--help" {
		fmt.Fprint(out, usage)
		return nil
	}

	application, err := newApp(out)
	if err != nil {
		return err
	}

	switch command {
	case "serve":
		return application.serve(rest)
	case "report":
		return application.reportCmd(rest)
	case "backlog":
		return application.backlogCmd(rest)
	case "queue":
		return application.queueCmd(rest)
	case "picklist":
		return application.pickListCmd(rest)
	case "digest":
		return application.digestCmd(rest)
	case "stock":
		return application.stockCmd(rest)
	case "run":
		return application.runCmd(rest)
	default:
		fmt.Fprint(out, usage)
		return fmt.Errorf("unknown command %q: %w", command, errs.ErrInvalid)
	}
}

// newApp builds the service graph and loads the demo data set.
func newApp(out io.Writer) (*app, error) {
	st := store.New()
	now := time.Now
	orders := workorder.New(st, now)
	if err := seed.Load(st); err != nil {
		return nil, err
	}
	if err := seed.WorkOrders(orders, now()); err != nil {
		return nil, err
	}
	parts := inventory.New(st)
	return &app{
		store:     st,
		orders:    orders,
		inventory: parts,
		report:    report.New(st, orders, sla.DefaultPolicy()),
		now:       now,
		out:       out,
	}, nil
}

func (a *app) serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(a.out)
	addr := fs.String("addr", "127.0.0.1:8317", "listen address")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("serve: %w", errs.ErrInvalid)
	}

	logger := log.New(os.Stderr, "opsflow ", log.LstdFlags)
	handler := api.NewServer(api.Deps{
		Store:     a.store,
		Orders:    a.orders,
		Inventory: a.inventory,
		Report:    a.report,
		Now:       a.now,
		Logger:    logger,
	})
	server := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Printf("listening on %s", *addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}

func (a *app) reportCmd(args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(a.out)
	format := fs.String("format", "json", "output format: json or csv")
	outPath := fs.String("out", "", "write to this file instead of stdout")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("report: %w", errs.ErrInvalid)
	}
	encoding, err := exportx.ParseFormat(*format)
	if err != nil {
		return err
	}
	summary, err := a.report.Build(a.now())
	if err != nil {
		return err
	}
	render := func(w io.Writer) error { return exportx.WriteSummary(w, encoding, summary) }
	if *outPath != "" {
		return exportx.ToFile(*outPath, render)
	}
	return render(a.out)
}

func (a *app) backlogCmd(args []string) error {
	fs := flag.NewFlagSet("backlog", flag.ContinueOnError)
	fs.SetOutput(a.out)
	site := fs.String("site", "", "site id")
	format := fs.String("format", "csv", "output format: json or csv")
	outPath := fs.String("out", "", "write to this file instead of stdout")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("backlog: %w", errs.ErrInvalid)
	}
	if *site == "" {
		return fmt.Errorf("backlog: -site is required: %w", errs.ErrInvalid)
	}
	encoding, err := exportx.ParseFormat(*format)
	if err != nil {
		return err
	}
	rows, err := a.report.Backlog(*site, a.now())
	if err != nil {
		return err
	}
	render := func(w io.Writer) error { return exportx.WriteBacklog(w, encoding, rows) }
	if *outPath != "" {
		return exportx.ToFile(*outPath, render)
	}
	return render(a.out)
}

func (a *app) queueCmd(args []string) error {
	fs := flag.NewFlagSet("queue", flag.ContinueOnError)
	fs.SetOutput(a.out)
	site := fs.String("site", "", "site id, empty for every site")
	format := fs.String("format", "csv", "output format: json or csv")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("queue: %w", errs.ErrInvalid)
	}
	encoding, err := exportx.ParseFormat(*format)
	if err != nil {
		return err
	}
	return exportx.WriteWorkOrders(a.out, encoding, a.orders.Queue(*site))
}

func (a *app) pickListCmd(args []string) error {
	fs := flag.NewFlagSet("picklist", flag.ContinueOnError)
	fs.SetOutput(a.out)
	routeID := fs.String("route", "R-1", "route id")
	warehouse := fs.String("warehouse", "WH-NORTH", "warehouse id")
	staging := fs.String("staging", "P-GLOVES:2", "shared staging lines, sku:qty separated by commas")
	orderIDs := fs.String("orders", "", "comma separated work order ids")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("picklist: %w", errs.ErrInvalid)
	}
	lines, err := parsePartLines(*staging)
	if err != nil {
		return err
	}
	ids := splitList(*orderIDs)
	if len(ids) == 0 {
		for _, wo := range a.orders.Queue("") {
			ids = append(ids, wo.ID)
		}
	}
	lists, err := a.inventory.PlanRoute(inventory.Route{
		ID:        *routeID,
		Warehouse: *warehouse,
		Staging:   lines,
	}, ids)
	if err != nil {
		return err
	}
	for _, list := range lists {
		fmt.Fprintf(a.out, "%s %s (%d pieces)\n", list.RouteID, list.WorkOrderID, list.TotalQty())
		for _, line := range list.Lines {
			fmt.Fprintf(a.out, "  %-12s %d\n", line.SKU, line.Qty)
		}
	}
	return nil
}

func (a *app) digestCmd(args []string) error {
	fs := flag.NewFlagSet("digest", flag.ContinueOnError)
	fs.SetOutput(a.out)
	orderIDs := fs.String("orders", "", "comma separated work order ids")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("digest: %w", errs.ErrInvalid)
	}
	ids := splitList(*orderIDs)
	if len(ids) == 0 {
		return fmt.Errorf("digest: -orders is required: %w", errs.ErrInvalid)
	}
	digest, err := a.report.Digest(ids)
	if err != nil {
		return err
	}
	for _, entry := range digest.Entries {
		fmt.Fprintf(a.out, "%s\t%s\t%s\t%s\n", entry.WorkOrderID, entry.Status, entry.Priority, entry.Technician)
	}
	for _, missing := range digest.Missing {
		fmt.Fprintf(a.out, "%s\tmissing\n", missing)
	}
	return nil
}

func (a *app) stockCmd(args []string) error {
	fs := flag.NewFlagSet("stock", flag.ContinueOnError)
	fs.SetOutput(a.out)
	warehouse := fs.String("warehouse", "", "warehouse id, empty for every warehouse")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("stock: %w", errs.ErrInvalid)
	}
	for _, part := range a.inventory.StockReport(*warehouse) {
		fmt.Fprintf(a.out, "%s\t%s\ton_hand=%d\treserved=%d\tavailable=%d\n",
			part.Warehouse, part.SKU, part.OnHand, part.Reserved, part.Available())
	}
	return nil
}

func (a *app) runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(a.out)
	kind := fs.String("kind", dispatch.KindDispatch, "job kind: "+strings.Join(dispatch.KnownKinds(), ", "))
	site := fs.String("site", "", "plan the batch from the open work orders of this site")
	orderIDs := fs.String("orders", "", "comma separated work order ids")
	workers := fs.Int("workers", 2, "parallel workers")
	attempts := fs.Int("attempts", 3, "maximum attempts per job")
	timeout := fs.Duration("timeout", 0, "abort the batch after this duration")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("run: %w", errs.ErrInvalid)
	}

	jobs := dispatch.PlanJobs(*kind, splitList(*orderIDs))
	if len(jobs) == 0 {
		jobs = dispatch.PlanBatch(a.orders, *site, *kind)
	}
	if len(jobs) == 0 {
		return fmt.Errorf("run: nothing to do: %w", errs.ErrInvalid)
	}

	ctx := context.Background()
	if *timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}

	batch := runner.New(dispatch.New(a.orders, a.inventory), runner.Config{
		Workers:     *workers,
		MaxAttempts: *attempts,
		Backoff:     50 * time.Millisecond,
	})
	summary, runErr := batch.Run(ctx, jobs)
	fmt.Fprintf(a.out, "total=%d executed=%d succeeded=%d failed=%d skipped=%d aborted=%t\n",
		summary.Total, summary.Executed, summary.Succeeded, summary.Failed, summary.Skipped, summary.Aborted)
	for _, res := range summary.Results {
		fmt.Fprintf(a.out, "%s\t%s\tattempts=%d\t%s\n", res.JobID, res.Outcome, res.Attempts, res.Err)
	}
	return runErr
}

// parsePartLines parses a "sku:qty,sku:qty" list.
func parsePartLines(spec string) ([]model.PartLine, error) {
	out := []model.PartLine{}
	for _, item := range splitList(spec) {
		sku, qtyText, ok := strings.Cut(item, ":")
		if !ok {
			return nil, fmt.Errorf("parse part line %q: expected sku:qty: %w", item, errs.ErrInvalid)
		}
		qty, err := strconv.Atoi(strings.TrimSpace(qtyText))
		if err != nil || qty <= 0 {
			return nil, fmt.Errorf("parse part line %q: qty must be a positive integer: %w", item, errs.ErrInvalid)
		}
		out = append(out, model.PartLine{SKU: strings.TrimSpace(sku), Qty: qty})
	}
	return out, nil
}

// splitList splits a comma separated list and drops empty entries.
func splitList(spec string) []string {
	out := []string{}
	for _, item := range strings.Split(spec, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
