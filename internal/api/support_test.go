package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"opsflow/internal/api"
	"opsflow/internal/inventory"
	"opsflow/internal/report"
	"opsflow/internal/seed"
	"opsflow/internal/sla"
	"opsflow/internal/store"
	"opsflow/internal/workorder"
)

// baseTime is a Wednesday inside the staffed window of every demo site.
var baseTime = time.Date(2026, 6, 17, 9, 0, 0, 0, time.UTC)

// clock is a manually advanced clock so lifecycle timing is deterministic.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock(start time.Time) *clock { return &clock{now: start} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// env is a fully wired opsflow instance backed by the demo data set.
type env struct {
	t         *testing.T
	clock     *clock
	store     *store.Store
	orders    *workorder.Service
	inventory *inventory.Service
	report    *report.Service
	server    *api.Server
}

// newEnv builds an instance that already contains the demo reference data and
// the demo work orders.
func newEnv(t *testing.T) *env {
	t.Helper()
	clk := newClock(baseTime)
	st := store.New()
	orders := workorder.New(st, clk.Now)
	if err := seed.Load(st); err != nil {
		t.Fatalf("load reference data: %v", err)
	}
	if err := seed.WorkOrders(orders, baseTime); err != nil {
		t.Fatalf("load work orders: %v", err)
	}
	parts := inventory.New(st)
	rep := report.New(st, orders, sla.DefaultPolicy())
	return &env{
		t:         t,
		clock:     clk,
		store:     st,
		orders:    orders,
		inventory: parts,
		report:    rep,
		server: api.NewServer(api.Deps{
			Store:     st,
			Orders:    orders,
			Inventory: parts,
			Report:    rep,
			Now:       clk.Now,
		}),
	}
}

// with rebinds the instance to a subtest so failures are reported there.
func (e *env) with(t *testing.T) *env {
	bound := *e
	bound.t = t
	return &bound
}

// do performs an HTTP request against the server and returns the recorder.
func (e *env) do(method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.server.ServeHTTP(rec, req)
	return rec
}

// decodeBody decodes a JSON response body into target.
func (e *env) decodeBody(rec *httptest.ResponseRecorder, target any) {
	e.t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), target); err != nil {
		e.t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
}

// expectStatus fails when the response status differs from want.
func (e *env) expectStatus(rec *httptest.ResponseRecorder, want int, what string) {
	e.t.Helper()
	if rec.Code != want {
		e.t.Fatalf("%s: status = %d, want %d; body = %s", what, rec.Code, want, rec.Body.String())
	}
}

// workOrderBody is the decoded shape of a work order response.
type workOrderBody struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	SiteID         string            `json:"site_id"`
	Priority       string            `json:"priority"`
	Status         string            `json:"status"`
	ResumeFrom     string            `json:"resume_from"`
	Labels         map[string]string `json:"labels"`
	BlockedMinutes int               `json:"blocked_minutes"`
	Technician     string            `json:"technician"`
	History        []struct {
		From string `json:"from"`
		To   string `json:"to"`
		Note string `json:"note"`
	} `json:"history"`
}

// getWorkOrder fetches a work order and requires HTTP 200.
func (e *env) getWorkOrder(id string) workOrderBody {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/workorders/"+id, nil)
	e.expectStatus(rec, http.StatusOK, "get work order "+id)
	var body workOrderBody
	e.decodeBody(rec, &body)
	return body
}
