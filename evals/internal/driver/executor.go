package driver

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"
)

type completedCase struct {
	index   int
	trace   Trace
	elapsed int64
}

// runPending has a single writer. The trace must be durable before the result
// becomes a checkpoint, so a failed write leaves the case eligible for retry.
func (h *history) runPending(ctx context.Context, cfg Config, indices []int) error {
	f, err := os.OpenFile(h.journal(), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	pending := make(chan int, len(indices))
	for _, i := range indices {
		pending <- i
	}
	close(pending)
	execute := func(ctx context.Context, i int) Trace {
		return executeCase(ctx, cfg, h.slots[i].Case)
	}
	err = runWorkers(ctx, min(cfg.Concurrency, len(indices)), pending, execute, func(item completedCase) error {
		if err := h.commit(cfg, f, item); err != nil {
			return fmt.Errorf("commit case %s: %w", h.slots[item.index].key(), err)
		}
		return nil
	})
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// runWorkers limits concurrent executions and serializes collection. It waits
// for every in-flight execution to exit before releasing the batch.
func runWorkers(parent context.Context, concurrency int, pending <-chan int, execute func(context.Context, int) Trace, collect func(completedCase) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	done := make(chan completedCase)
	var wg sync.WaitGroup
	for range concurrency {
		wg.Go(func() {
			for {
				var i int
				var ok bool
				select {
				case i, ok = <-pending:
				case <-ctx.Done():
					return
				}
				if !ok || ctx.Err() != nil {
					return
				}
				start := time.Now()
				trace := execute(ctx, i)
				if ctx.Err() != nil {
					return
				}
				select {
				case done <- completedCase{index: i, trace: trace, elapsed: time.Since(start).Milliseconds()}:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() { wg.Wait(); close(done) }()
	for item := range done {
		if err := collect(item); err != nil {
			cancel()
			wg.Wait()
			return err
		}
	}
	return parent.Err()
}
