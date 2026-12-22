package driver

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWorkerFailureCancelsAndJoinsInFlightCase(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pending := make(chan int, 2)
	pending <- 0
	pending <- 1
	close(pending)
	started, stopped := make(chan struct{}), make(chan struct{})
	execute := func(ctx context.Context, i int) (Trace, EvalResult) {
		if i == 0 {
			select {
			case <-started:
			case <-ctx.Done():
			}
			return Trace{FinalOutput: "ready"}, EvalResult{}
		}
		close(started)
		<-ctx.Done()
		close(stopped)
		return Trace{}, EvalResult{}
	}
	writeErr := errors.New("write failed")
	err := runWorkers(ctx, 2, pending, execute, func(item completedCase) error {
		if item.index != 0 || item.trace.FinalOutput != "ready" {
			t.Fatalf("unexpected completion: %+v", item)
		}
		return writeErr
	})
	if !errors.Is(err, writeErr) {
		t.Fatalf("lost collector error: %v", err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("worker still running after return")
	}
}

func TestWorkerCancellationBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pending := make(chan int, 1)
	pending <- 0
	close(pending)
	err := runWorkers(ctx, 1, pending, func(context.Context, int) (Trace, EvalResult) {
		t.Error("started a canceled case")
		return Trace{}, EvalResult{}
	}, func(completedCase) error {
		t.Error("committed a canceled case")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
