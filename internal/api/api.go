// Package api exposes the opsflow use cases over HTTP.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"opsflow/internal/dispatch"
	"opsflow/internal/errs"
	"opsflow/internal/inventory"
	"opsflow/internal/model"
	"opsflow/internal/report"
	"opsflow/internal/runner"
	"opsflow/internal/sla"
	"opsflow/internal/store"
	"opsflow/internal/workorder"
)

// Deps are the services the HTTP layer talks to.
type Deps struct {
	Store     *store.Store
	Orders    *workorder.Service
	Inventory *inventory.Service
	Report    *report.Service
	Now       func() time.Time
	Logger    *log.Logger
}

// Server is the opsflow HTTP handler.
type Server struct {
	deps Deps
	mux  *http.ServeMux
}

// NewServer wires the routes.
func NewServer(deps Deps) *Server {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	s := &Server{deps: deps, mux: http.NewServeMux()}
	s.routes()
	return s
}

// ServeHTTP implements http.Handler and recovers panics as 500 responses.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			if s.deps.Logger != nil {
				s.deps.Logger.Printf("panic serving %s %s: %v", r.Method, r.URL.Path, rec)
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"detail": "internal error",
			})
		}
	}()
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.health)
	s.mux.HandleFunc("GET /api/workorders", s.listWorkOrders)
	s.mux.HandleFunc("POST /api/workorders", s.createWorkOrder)
	s.mux.HandleFunc("POST /api/workorders/import", s.importWorkOrders)
	s.mux.HandleFunc("GET /api/workorders/{id}", s.getWorkOrder)
	s.mux.HandleFunc("POST /api/workorders/{id}/transition", s.transitionWorkOrder)
	s.mux.HandleFunc("POST /api/workorders/{id}/schedule", s.scheduleWorkOrder)
	s.mux.HandleFunc("POST /api/workorders/{id}/assign", s.assignWorkOrder)
	s.mux.HandleFunc("POST /api/workorders/{id}/block", s.blockWorkOrder)
	s.mux.HandleFunc("POST /api/workorders/{id}/resume", s.resumeWorkOrder)
	s.mux.HandleFunc("PUT /api/workorders/{id}/labels", s.putLabel)
	s.mux.HandleFunc("POST /api/workorders/{id}/parts", s.addPart)
	s.mux.HandleFunc("GET /api/sites", s.listSites)
	s.mux.HandleFunc("GET /api/sites/{id}/backlog", s.siteBacklog)
	s.mux.HandleFunc("GET /api/report/summary", s.reportSummary)
	s.mux.HandleFunc("POST /api/report/digest", s.reportDigest)
	s.mux.HandleFunc("GET /api/inventory/{warehouse}", s.stock)
	s.mux.HandleFunc("POST /api/routes/picklists", s.pickLists)
	s.mux.HandleFunc("POST /api/batches/run", s.runBatch)
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"time":   s.deps.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) listWorkOrders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := store.WorkOrderFilter{
		SiteID:   q.Get("site_id"),
		Status:   model.Status(q.Get("status")),
		Priority: model.Priority(q.Get("priority")),
		OpenOnly: q.Get("open") == "true",
	}
	if filter.Status != "" && !model.ValidStatus(filter.Status) {
		writeError(w, fmt.Errorf("list work orders: unknown status %q: %w", filter.Status, errs.ErrInvalid))
		return
	}
	orders := s.deps.Orders.List(filter)
	writeJSON(w, http.StatusOK, map[string]any{
		"items": orders,
		"count": len(orders),
	})
}

func (s *Server) createWorkOrder(w http.ResponseWriter, r *http.Request) {
	var req workorder.CreateRequest
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	wo, err := s.deps.Orders.Create(req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, wo)
}

func (s *Server) importWorkOrders(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Records []workorder.ImportRecord `json:"records"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	result, err := s.deps.Orders.Import(req.Records)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) getWorkOrder(w http.ResponseWriter, r *http.Request) {
	wo, err := s.deps.Orders.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) transitionWorkOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	wo, err := s.deps.Orders.Transition(r.PathValue("id"), model.Status(req.Status), req.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) scheduleWorkOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ScheduledAt string `json:"scheduled_at"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	at, parseErr := time.Parse(time.RFC3339, req.ScheduledAt)
	if parseErr != nil {
		writeError(w, fmt.Errorf("schedule: scheduled_at %q: %w", req.ScheduledAt, errs.ErrInvalid))
		return
	}
	wo, err := s.deps.Orders.Schedule(r.PathValue("id"), at)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) assignWorkOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TechnicianID string `json:"technician_id"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	wo, err := s.deps.Orders.Assign(r.PathValue("id"), req.TechnicianID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) blockWorkOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	wo, err := s.deps.Orders.Block(r.PathValue("id"), req.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) resumeWorkOrder(w http.ResponseWriter, r *http.Request) {
	wo, err := s.deps.Orders.Resume(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) putLabel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	wo, err := s.deps.Orders.SetLabel(r.PathValue("id"), req.Key, req.Value)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) addPart(w http.ResponseWriter, r *http.Request) {
	var req model.PartLine
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	wo, err := s.deps.Orders.AddPart(r.PathValue("id"), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wo)
}

func (s *Server) listSites(w http.ResponseWriter, _ *http.Request) {
	sites := s.deps.Store.ListSites()
	writeJSON(w, http.StatusOK, map[string]any{"items": sites, "count": len(sites)})
}

func (s *Server) siteBacklog(w http.ResponseWriter, r *http.Request) {
	rows, err := s.deps.Report.Backlog(r.PathValue("id"), s.deps.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows, "count": len(rows)})
}

func (s *Server) reportSummary(w http.ResponseWriter, _ *http.Request) {
	summary, err := s.deps.Report.Build(s.deps.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) reportDigest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	digest, err := s.deps.Report.Digest(req.IDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, digest)
}

func (s *Server) stock(w http.ResponseWriter, r *http.Request) {
	parts := s.deps.Inventory.StockReport(r.PathValue("warehouse"))
	writeJSON(w, http.StatusOK, map[string]any{"items": parts, "count": len(parts)})
}

func (s *Server) pickLists(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Route        inventory.Route `json:"route"`
		WorkOrderIDs []string        `json:"work_order_ids"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	lists, err := s.deps.Inventory.PlanRoute(req.Route, req.WorkOrderIDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": lists, "count": len(lists)})
}

func (s *Server) runBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind         string   `json:"kind"`
		SiteID       string   `json:"site_id"`
		WorkOrderIDs []string `json:"work_order_ids"`
		TimeoutMS    int      `json:"timeout_ms"`
		Workers      int      `json:"workers"`
		MaxAttempts  int      `json:"max_attempts"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if req.Kind == "" {
		writeError(w, fmt.Errorf("run batch: kind is required: %w", errs.ErrInvalid))
		return
	}
	handler := dispatch.New(s.deps.Orders, s.deps.Inventory)
	jobs := dispatch.PlanJobs(req.Kind, req.WorkOrderIDs)
	if len(jobs) == 0 && req.SiteID != "" {
		jobs = dispatch.PlanBatch(s.deps.Orders, req.SiteID, req.Kind)
	}
	batch := runner.New(handler, runner.Config{
		Workers:     req.Workers,
		MaxAttempts: req.MaxAttempts,
	})

	ctx := r.Context()
	if req.TimeoutMS > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	summary, err := batch.Run(ctx, jobs)
	status := http.StatusOK
	payload := map[string]any{"summary": summary}
	if err != nil {
		status = http.StatusAccepted
		payload["detail"] = err.Error()
	}
	writeJSON(w, status, payload)
}

// Policy exposes the SLA policy used by the HTTP layer.
func Policy() sla.Policy { return sla.DefaultPolicy() }

func decode(r *http.Request, target any) error {
	if r.Body == nil {
		return fmt.Errorf("decode body: empty body: %w", errs.ErrInvalid)
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return fmt.Errorf("decode body: %v: %w", err, errs.ErrInvalid)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if payload == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	writeJSON(w, StatusFor(err), map[string]string{"detail": err.Error()})
}

// StatusFor maps a service error onto an HTTP status code.
//
// The mapping relies on the sentinel chain, so every layer between the origin
// of the failure and this function has to keep the cause reachable.
func StatusFor(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, errs.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, errs.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, errs.ErrConflict),
		errors.Is(err, errs.ErrIllegalTransition),
		errors.Is(err, errs.ErrInsufficientStock):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
