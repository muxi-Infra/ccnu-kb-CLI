package evalrun

import (
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"
)

func withFixedNow(t *testing.T, ts time.Time) {
	t.Helper()
	prev := nowFunc
	nowFunc = func() time.Time { return ts }
	t.Cleanup(func() { nowFunc = prev })
}

func TestOpenBatchDefaultDailySequence(t *testing.T) {
	withFixedNow(t, time.Date(2026, 12, 29, 15, 4, 5, 0, time.FixedZone("CST", 8*3600)))
	root := t.TempDir()

	// Seed directories that should NOT affect today's sequence counter:
	// - previous date runs
	// - legacy UTC timestamp + nanoseconds format
	// - 6-digit HHMMSS timestamp format
	for _, existing := range []string{
		"20261228-05-agy",
		"20261229-092256.883706900-agy",
		"20261229-145902-codex",
		"review-20261229-01",
	} {
		if err := os.Mkdir(filepath.Join(root, existing), 0700); err != nil {
			t.Fatal(err)
		}
	}

	runners := []string{"agy", "codex", "replay"}
	want := []string{"20261229-01-agy", "20261229-02-codex", "20261229-03-replay"}
	for i, runner := range runners {
		dir, err := OpenBatch(root, "", false, Manifest{Version: 4, Runner: runner})
		if err != nil {
			t.Fatalf("OpenBatch(%s): %v", runner, err)
		}
		if got := filepath.Base(dir); got != want[i] {
			t.Fatalf("run %d: got %q, want %q", i, got, want[i])
		}
	}
}

func TestOpenBatchSequenceContinuesPast99(t *testing.T) {
	withFixedNow(t, time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local))
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "20261229-99-agy"), 0700); err != nil {
		t.Fatal(err)
	}

	dir, err := OpenBatch(root, "", false, Manifest{Version: 4, Runner: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(dir); got != "20261229-100-codex" {
		t.Fatalf("got %q, want %q", got, "20261229-100-codex")
	}
}

func TestOpenBatchConcurrentDefaultIDs(t *testing.T) {
	withFixedNow(t, time.Date(2026, 12, 29, 16, 0, 0, 0, time.Local))
	root := t.TempDir()

	const n = 8
	var wg sync.WaitGroup
	ids := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			dir, err := OpenBatch(root, "", false, Manifest{Version: 4, Runner: "agy"})
			if err != nil {
				errs[idx] = err
				return
			}
			ids[idx] = filepath.Base(dir)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d failed: %v", i, err)
		}
	}
	sort.Strings(ids)
	want := []string{
		"20261229-01-agy",
		"20261229-02-agy",
		"20261229-03-agy",
		"20261229-04-agy",
		"20261229-05-agy",
		"20261229-06-agy",
		"20261229-07-agy",
		"20261229-08-agy",
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids[%d] = %q, want %q (all: %v)", i, ids[i], want[i], ids)
		}
	}
}
