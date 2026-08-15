// Package runner executes maintenance jobs in parallel with bounded retries.
//
// The runner is used by the opsflow CLI to push a batch of work orders through
// the lifecycle. Callers control the batch through the context they pass to
// Run: cancelling it, or letting its deadline expire, has to stop the batch.
package runner

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"opsflow/internal/errs"
)

// Job is one unit of work handed to the handler.
type Job struct {
	ID          string `json:"id"`
	WorkOrderID string `json:"work_order_id"`
	Kind        string `json:"kind"`
	Payload     string `json:"payload,omitempty"`
}

// Handler executes a single job.
type Handler interface {
	Execute(ctx context.Context, job Job) error
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, job Job) error

// Execute implements Handler.
func (f HandlerFunc) Execute(ctx context.Context, job Job) error { return f(ctx, job) }

// Outcome is the terminal state of a job inside one Run.
type Outcome string

// Job outcomes.
const (
	// OutcomeDone means the handler eventually reported success.
	OutcomeDone Outcome = "done"
	// OutcomePermanent means the handler reported a failure that retrying
	// cannot fix.
	OutcomePermanent Outcome = "permanent"
	// OutcomeRetryExhausted means every attempt failed with a retryable error.
	OutcomeRetryExhausted Outcome = "retry_exhausted"
	// OutcomeAborted means the batch was stopped while the job was running.
	OutcomeAborted Outcome = "aborted"
	// OutcomeSkipped means the job was never handed to the handler.
	OutcomeSkipped Outcome = "skipped"
)

// JobResult is the per job report of one Run.
type JobResult struct {
	JobID    string  `json:"job_id"`
	Outcome  Outcome `json:"outcome"`
	Attempts int     `json:"attempts"`
	Err      string  `json:"error,omitempty"`
}

// Summary is the batch level report of one Run.
type Summary struct {
	Total     int         `json:"total"`
	Executed  int         `json:"executed"`
	Succeeded int         `json:"succeeded"`
	Failed    int         `json:"failed"`
	Skipped   int         `json:"skipped"`
	Aborted   bool        `json:"aborted"`
	Results   []JobResult `json:"results"`
}

// Config configures a Runner.
type Config struct {
	// Workers is the maximum number of jobs executed at the same time.
	Workers int
	// MaxAttempts bounds how often a retryable failure is retried.
	MaxAttempts int
	// Backoff is the pause between two attempts of the same job.
	Backoff time.Duration
}

// withDefaults fills in the shipped defaults.
func (c Config) withDefaults() Config {
	if c.Workers < 1 {
		c.Workers = 1
	}
	if c.MaxAttempts < 1 {
		c.MaxAttempts = 1
	}
	if c.Backoff < 0 {
		c.Backoff = 0
	}
	return c
}

// Runner executes batches of jobs.
type Runner struct {
	handler Handler
	cfg     Config
}

// New builds a runner.
func New(handler Handler, cfg Config) *Runner {
	return &Runner{handler: handler, cfg: cfg.withDefaults()}
}

// Run executes every job and reports the batch outcome.
//
// The context passed by the caller bounds the whole batch: once it is done, no
// further job is handed to the handler and Run reports the context error.
func (r *Runner) Run(ctx context.Context, jobs []Job) (Summary, error) {
	summary := Summary{Total: len(jobs), Results: []JobResult{}}
	if r.handler == nil {
		return summary, fmt.Errorf("runner: no handler configured: %w", errs.ErrInvalid)
	}
	if len(jobs) == 0 {
		return summary, nil
	}
	if err := ctx.Err(); err != nil {
		summary.Aborted = true
		summary.Skipped = summary.Total
		return summary, err
	}

	runCtx := ctx

	workers := r.cfg.Workers
	if workers > len(jobs) {
		workers = len(jobs)
	}

	queue := make(chan Job)
	results := make(chan JobResult, len(jobs))

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.work(runCtx, queue, results)
		}()
	}

	go func() {
		defer close(queue)
		for _, job := range jobs {
			select {
			case <-runCtx.Done():
				return
			case queue <- job:
			}
		}
	}()

	wg.Wait()
	close(results)

	for res := range results {
		summary.Results = append(summary.Results, res)
		switch res.Outcome {
		case OutcomeDone:
			summary.Executed++
			summary.Succeeded++
		case OutcomePermanent, OutcomeRetryExhausted, OutcomeAborted:
			summary.Executed++
			summary.Failed++
		}
	}
	summary.Skipped = summary.Total - summary.Executed
	sort.Slice(summary.Results, func(i, j int) bool {
		return summary.Results[i].JobID < summary.Results[j].JobID
	})

	if err := ctx.Err(); err != nil {
		summary.Aborted = true
		return summary, err
	}
	return summary, nil
}

// work pulls jobs off the queue until it is closed or the batch is stopped.
func (r *Runner) work(ctx context.Context, queue <-chan Job, results chan<- JobResult) {
	for job := range queue {
		if err := ctx.Err(); err != nil {
			results <- JobResult{JobID: job.ID, Outcome: OutcomeSkipped, Err: err.Error()}
			continue
		}
		results <- r.attempt(ctx, job)
	}
}

// attempt runs one job, retrying retryable failures up to MaxAttempts times.
func (r *Runner) attempt(ctx context.Context, job Job) JobResult {
	res := JobResult{JobID: job.ID}
	for attempt := 1; attempt <= r.cfg.MaxAttempts; attempt++ {
		res.Attempts = attempt
		err := r.handler.Execute(ctx, job)
		if err == nil {
			res.Outcome = OutcomeDone
			res.Err = ""
			return res
		}
		res.Err = err.Error()
		if errs.Permanent(err) {
			res.Outcome = OutcomePermanent
			return res
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			res.Outcome = OutcomeAborted
			return res
		}
		if attempt < r.cfg.MaxAttempts && r.cfg.Backoff > 0 {
			if !sleep(ctx, r.cfg.Backoff) {
				res.Outcome = OutcomeAborted
				return res
			}
		}
	}
	res.Outcome = OutcomeRetryExhausted
	return res
}

// sleep waits for d and reports whether the wait completed.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
