package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
func runPending(ctx context.Context, cfg Config, dir, path string, cases []TestCase, pending <-chan int, results []EvalResult) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	execute := func(ctx context.Context, i int) Trace { return executeCase(ctx, cfg, cases[i]) }
	commit := func(tc TestCase, item completedCase) error {
		if err := saveTraceFile(filepath.Join(dir, "traces"), tc.ID, item.trace); err != nil {
			return err
		}
		if cfg.Runner != "replay" && cfg.TracesDir != "" {
			if err := saveTraceFile(cfg.TracesDir, tc.ID, item.trace); err != nil {
				return err
			}
		}
		result := EvaluateCase(tc, item.trace, cfg.SkillName)
		result.DurationMs = item.elapsed
		if err := enc.Encode(result); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		results[item.index] = result
		printCaseLine(result)
		return nil
	}
	err = runWorkers(ctx, cfg.Concurrency, pending, execute, func(item completedCase) error {
		tc := cases[item.index]
		if err := commit(tc, item); err != nil {
			return fmt.Errorf("commit case %s: %w", tc.ID, err)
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
