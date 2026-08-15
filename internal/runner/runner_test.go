package runner_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"opsflow/internal/errs"
	"opsflow/internal/runner"
)

func TestRunWithoutJobsIsANoOp(t *testing.T) {
	batch := runner.New(runner.HandlerFunc(func(context.Context, runner.Job) error {
		t.Fatal("handler must not be called")
		return nil
	}), runner.Config{})

	summary, err := batch.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if summary.Total != 0 || summary.Executed != 0 {
		t.Fatalf("summary = %+v, want an empty batch", summary)
	}
}

func TestRunWithoutHandlerIsRejected(t *testing.T) {
	batch := runner.New(nil, runner.Config{})
	if _, err := batch.Run(context.Background(), jobs("j1")); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("err = %v, want invalid request", err)
	}
}

func TestPermanentFailuresAreNotRetried(t *testing.T) {
	attempts := 0
	batch := runner.New(runner.HandlerFunc(func(context.Context, runner.Job) error {
		attempts++
		return fmt.Errorf("cannot dispatch: %w", errs.ErrIllegalTransition)
	}), runner.Config{Workers: 1, MaxAttempts: 5})

	summary, err := batch.Run(context.Background(), jobs("j1"))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if attempts != 1 {
		t.Fatalf("handler attempts = %d, want 1", attempts)
	}
	if summary.Results[0].Outcome != runner.OutcomePermanent {
		t.Fatalf("outcome = %q, want permanent", summary.Results[0].Outcome)
	}
	if summary.Results[0].Attempts != 1 {
		t.Fatalf("reported attempts = %d, want 1", summary.Results[0].Attempts)
	}
	if summary.Failed != 1 || summary.Succeeded != 0 {
		t.Fatalf("summary = %+v, want one failed job", summary)
	}
}

func TestRetryableFailuresAreRetriedUpToTheLimit(t *testing.T) {
	attempts := 0
	batch := runner.New(runner.HandlerFunc(func(context.Context, runner.Job) error {
		attempts++
		return errors.New("warehouse api unreachable")
	}), runner.Config{Workers: 1, MaxAttempts: 3})

	summary, err := batch.Run(context.Background(), jobs("j1"))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("handler attempts = %d, want 3", attempts)
	}
	if summary.Results[0].Outcome != runner.OutcomeRetryExhausted {
		t.Fatalf("outcome = %q, want retry_exhausted", summary.Results[0].Outcome)
	}
	if summary.Results[0].Attempts != 3 {
		t.Fatalf("reported attempts = %d, want 3", summary.Results[0].Attempts)
	}
}

func TestRetryableFailureThatRecoversIsReportedAsDone(t *testing.T) {
	attempts := 0
	batch := runner.New(runner.HandlerFunc(func(context.Context, runner.Job) error {
		attempts++
		if attempts < 3 {
			return errors.New("temporary glitch")
		}
		return nil
	}), runner.Config{Workers: 1, MaxAttempts: 4})

	summary, err := batch.Run(context.Background(), jobs("j1"))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if summary.Results[0].Outcome != runner.OutcomeDone {
		t.Fatalf("outcome = %q, want done", summary.Results[0].Outcome)
	}
	if summary.Results[0].Attempts != 3 {
		t.Fatalf("attempts = %d, want 3", summary.Results[0].Attempts)
	}
	if summary.Results[0].Err != "" {
		t.Fatalf("error = %q, want empty after recovery", summary.Results[0].Err)
	}
}

func TestResultsAreSortedByJobID(t *testing.T) {
	batch := runner.New(runner.HandlerFunc(func(context.Context, runner.Job) error {
		return nil
	}), runner.Config{Workers: 4, MaxAttempts: 1})

	summary, err := batch.Run(context.Background(), jobs("j9", "j1", "j5", "j3"))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	want := []string{"j1", "j3", "j5", "j9"}
	for i, res := range summary.Results {
		if res.JobID != want[i] {
			t.Fatalf("results = %+v, want sorted by job id %v", summary.Results, want)
		}
	}
}

func TestParallelWorkersExecuteEveryJobExactlyOnce(t *testing.T) {
	var mu sync.Mutex
	counts := map[string]int{}
	batch := runner.New(runner.HandlerFunc(func(_ context.Context, job runner.Job) error {
		mu.Lock()
		defer mu.Unlock()
		counts[job.ID]++
		return nil
	}), runner.Config{Workers: 4, MaxAttempts: 1})

	batchJobs := jobs("j1", "j2", "j3", "j4", "j5", "j6", "j7", "j8")
	summary, err := batch.Run(context.Background(), batchJobs)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if summary.Succeeded != len(batchJobs) {
		t.Fatalf("succeeded = %d, want %d", summary.Succeeded, len(batchJobs))
	}
	for _, job := range batchJobs {
		if counts[job.ID] != 1 {
			t.Fatalf("job %s executed %d times, want 1", job.ID, counts[job.ID])
		}
	}
}
