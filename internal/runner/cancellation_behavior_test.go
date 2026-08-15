package runner_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"opsflow/internal/runner"
)

// recordingHandler records the jobs it is asked to execute, in order.
type recordingHandler struct {
	seen []string
	// hook runs after the job is recorded and may inspect the context the
	// runner handed to the handler.
	hook func(ctx context.Context, job runner.Job) error
}

func (h *recordingHandler) Execute(ctx context.Context, job runner.Job) error {
	h.seen = append(h.seen, job.ID)
	if h.hook != nil {
		return h.hook(ctx, job)
	}
	return nil
}

func jobs(ids ...string) []runner.Job {
	out := make([]runner.Job, 0, len(ids))
	for _, id := range ids {
		out = append(out, runner.Job{ID: id, WorkOrderID: "WO-" + id, Kind: "dispatch"})
	}
	return out
}

// TestRunOnCancelledContextExecutesNothing checks the batch behaviour when the
// caller already gave up before the batch started.
func TestRunOnCancelledContextExecutesNothing(t *testing.T) {
	handler := &recordingHandler{}
	batch := runner.New(handler, runner.Config{Workers: 2, MaxAttempts: 3})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	summary, err := batch.Run(ctx, jobs("j1", "j2", "j3", "j4"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(handler.seen) != 0 {
		t.Fatalf("handler executed %v, want nothing", handler.seen)
	}
	if summary.Executed != 0 {
		t.Fatalf("executed = %d, want 0", summary.Executed)
	}
	if summary.Skipped != 4 {
		t.Fatalf("skipped = %d, want 4", summary.Skipped)
	}
	if !summary.Aborted {
		t.Fatal("aborted = false, want true")
	}
}

// TestRunOnExpiredDeadlineExecutesNothing checks the same behaviour for a
// deadline that already passed.
func TestRunOnExpiredDeadlineExecutesNothing(t *testing.T) {
	handler := &recordingHandler{}
	batch := runner.New(handler, runner.Config{Workers: 2, MaxAttempts: 2})

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	summary, err := batch.Run(ctx, jobs("j1", "j2"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if len(handler.seen) != 0 {
		t.Fatalf("handler executed %v, want nothing", handler.seen)
	}
	if summary.Executed != 0 || !summary.Aborted {
		t.Fatalf("summary = %+v, want nothing executed and aborted", summary)
	}
}

// TestRunStopsDispatchingAfterTheCallerCancels checks that a batch stops as
// soon as the caller cancels, and that the handler can observe the
// cancellation through the context it is given.
func TestRunStopsDispatchingAfterTheCallerCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handlerSawCancellation := false
	handler := &recordingHandler{
		hook: func(hctx context.Context, job runner.Job) error {
			if job.ID != "j2" {
				return nil
			}
			cancel()
			handlerSawCancellation = hctx.Err() != nil
			return nil
		},
	}
	batch := runner.New(handler, runner.Config{Workers: 1, MaxAttempts: 2})

	summary, err := batch.Run(ctx, jobs("j1", "j2", "j3", "j4"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if !handlerSawCancellation {
		t.Fatal("the handler did not observe the cancellation through its context")
	}
	if want := []string{"j1", "j2"}; !reflect.DeepEqual(handler.seen, want) {
		t.Fatalf("handler executed %v, want %v", handler.seen, want)
	}
	if summary.Executed != 2 {
		t.Fatalf("executed = %d, want 2", summary.Executed)
	}
	if summary.Skipped != 2 {
		t.Fatalf("skipped = %d, want 2", summary.Skipped)
	}
	if !summary.Aborted {
		t.Fatal("aborted = false, want true")
	}
}

// TestRunWithGenerousDeadlineExecutesEverything is the control case: a context
// that is not done must not stop the batch.
func TestRunWithGenerousDeadlineExecutesEverything(t *testing.T) {
	handler := &recordingHandler{}
	batch := runner.New(handler, runner.Config{Workers: 1, MaxAttempts: 2})

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	summary, err := batch.Run(ctx, jobs("j1", "j2", "j3", "j4"))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if want := []string{"j1", "j2", "j3", "j4"}; !reflect.DeepEqual(handler.seen, want) {
		t.Fatalf("handler executed %v, want %v", handler.seen, want)
	}
	if summary.Executed != 4 || summary.Succeeded != 4 || summary.Aborted {
		t.Fatalf("summary = %+v, want four succeeded jobs and no abort", summary)
	}
}

// TestRunPropagatesTheCallerContextToTheHandler checks that the handler is
// executed with a context that is derived from the caller context.
func TestRunPropagatesTheCallerContextToTheHandler(t *testing.T) {
	type ctxKey string
	const key ctxKey = "batch-id"

	var seenValue any
	handler := runner.HandlerFunc(func(hctx context.Context, _ runner.Job) error {
		seenValue = hctx.Value(key)
		return nil
	})
	batch := runner.New(handler, runner.Config{Workers: 1, MaxAttempts: 1})

	ctx := context.WithValue(context.Background(), key, "batch-77")
	if _, err := batch.Run(ctx, jobs("j1")); err != nil {
		t.Fatalf("run: %v", err)
	}
	if seenValue != "batch-77" {
		t.Fatalf("context value seen by the handler = %v, want batch-77", seenValue)
	}
}
