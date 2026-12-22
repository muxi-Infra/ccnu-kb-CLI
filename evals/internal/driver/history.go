package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"ccnu-kb-cli/internal/evalrun"
)

// A slot is a single independent measurement. Retries never allocate a new slot.
type slot struct {
	Case        TestCase
	Round       int
	First, Last EvalResult
}

func (s slot) key() string { return fmt.Sprintf("%s/%d", s.Case.ID, s.Round) }
func (s slot) next() (int, string) {
	if s.Last.Attempt > 0 {
		return s.Last.Attempt + 1, "retry"
	}
	if s.Round > 1 {
		return 1, "repeat"
	}
	return 1, "initial"
}

// Persist intended retries before starting workers so an interrupted
// --retry-failed can be continued with --resume.
type plan struct {
	Rounds  int            `json:"rounds"`
	Retries map[string]int `json:"target_attempts"`
}

type history struct {
	dir   string
	plan  plan
	slots []slot
	rows  []EvalResult
}

func (h *history) journal() string { return filepath.Join(h.dir, "results.jsonl") }

func openHistory(dir string, cfg Config, cases []TestCase) (*history, []int, error) {
	h := &history{dir: dir, plan: plan{Rounds: cfg.Repeat, Retries: map[string]int{}}}
	planPath := filepath.Join(dir, "plan.json")
	if cfg.existing() {
		raw, err := os.ReadFile(planPath)
		if err != nil {
			return nil, nil, err
		}
		if err = json.Unmarshal(raw, &h.plan); err != nil {
			return nil, nil, err
		}
	}
	if h.plan.Rounds < 1 || h.plan.Retries == nil || cfg.Append > int(^uint(0)>>1)/len(cases)-h.plan.Rounds {
		return nil, nil, errors.New("invalid batch plan")
	}
	original := h.plan.Rounds
	h.plan.Rounds += cfg.Append
	for round := 1; round <= h.plan.Rounds; round++ {
		for _, tc := range cases {
			h.slots = append(h.slots, slot{Case: tc, Round: round})
		}
	}
	if cfg.existing() {
		if err := h.restore(cfg.SkillName, cases, original); err != nil {
			return nil, nil, err
		}
	}
	pending, err := h.schedule(cfg, original)
	if err != nil {
		return nil, nil, err
	}
	if !cfg.existing() {
		if err := writeResults(h.journal(), nil); err != nil {
			return nil, nil, err
		}
	} else if err := repairTail(h.journal()); err != nil {
		return nil, nil, err
	}
	if len(pending) > 0 {
		if err := os.Remove(filepath.Join(dir, "summary.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
		if err := evalrun.WriteJSON(planPath, h.plan); err != nil {
			return nil, nil, err
		}
	}
	return h, pending, nil
}

func (h *history) restore(skillName string, cases []TestCase, original int) error {
	dir := h.dir
	indices := make(map[string]int, len(cases))
	for i, tc := range cases {
		indices[tc.ID] = i
	}
	if _, err := os.Stat(h.journal()); err != nil {
		return err
	}
	err := evalrun.ReadJournal(h.journal(), func(r EvalResult) error {
		i, ok := indices[r.ID]
		if !ok || r.RepeatIndex < 1 || r.RepeatIndex > original || r.Input != cases[i].Input {
			return fmt.Errorf("unexpected case/round %s/%d", r.ID, r.RepeatIndex)
		}
		s := &h.slots[(r.RepeatIndex-1)*len(cases)+i]
		n, why := s.next()
		if r.Attempt != n || r.ExecutionReason != why || n > max(1, h.plan.Retries[s.key()]) {
			return fmt.Errorf("unexpected attempt for %s", s.key())
		}
		if err := verifyRecord(dir, s.Case, r, skillName); err != nil {
			return err
		}
		h.add(s, r)
		return nil
	})
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if err == nil {
		var previous summary
		if json.Unmarshal(raw, &previous) != nil || previous.Rounds != original || previous.Total+previous.Retries != len(h.rows) {
			return errors.New("completed batch does not match journal")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return nil
}

func (h *history) schedule(cfg Config, original int) ([]int, error) {
	var pending []int
	for i := range h.slots {
		s := &h.slots[i]
		target := max(1, h.plan.Retries[s.key()])
		if s.Round <= original && s.Last.Attempt < target && (cfg.Append > 0 || cfg.RetryFailed) {
			return nil, errors.New("batch incomplete: use --resume before appending or retrying")
		}
		retry := cfg.RetryFailed && !s.Last.Passed
		resumeError := cfg.Resume && (s.Last.Status == "error" || s.Last.Status == "timeout")
		if s.Last.Attempt >= target && (retry || resumeError) {
			target++
			h.plan.Retries[s.key()] = target
		}
		if s.Last.Attempt < target {
			pending = append(pending, i)
		}
	}

	return pending, nil
}

func (h *history) add(s *slot, r EvalResult) {
	if r.Attempt == 1 {
		s.First = r
	}
	s.Last = r
	h.rows = append(h.rows, r)
}

// A newline is the journal commit marker. Only discard a torn final fragment.
func repairTail(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	size := end
	var buf [4096]byte
	for end > 0 {
		start := max(0, end-int64(len(buf)))
		chunk := buf[:end-start]
		if _, err := f.ReadAt(chunk, start); err != nil {
			return err
		}
		if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
			if i == len(chunk)-1 && end == size {
				return nil
			}
			return f.Truncate(start + int64(i+1))
		}
		end = start
	}
	return f.Truncate(0)
}

func traceName(id string, round, attempt int) string {
	return fmt.Sprintf("%s/%03d-%03d.json", id, round, attempt)
}

func verifyRecord(dir string, tc TestCase, r EvalResult, skillName string) error {
	if r.TracePath != "traces/"+traceName(tc.ID, r.RepeatIndex, r.Attempt) {
		return fmt.Errorf("invalid trace path for %s", tc.ID)
	}
	data, err := os.ReadFile(filepath.Join(dir, r.TracePath))
	if err != nil {
		return fmt.Errorf("read archived trace: %w", err)
	}
	if evalrun.Digest(data) != r.TraceSHA256 {
		return fmt.Errorf("trace digest mismatch: %s", r.TracePath)
	}
	var tr Trace
	if err := json.Unmarshal(data, &tr); err != nil {
		return fmt.Errorf("invalid archived trace %s: %w", r.TracePath, err)
	}
	expected := EvaluateCase(tc, tr, skillName)
	if r.JudgeCheck != nil {
		ApplyJudgeResult(&expected, *r.JudgeCheck)
	}
	expected.RepeatIndex, expected.Attempt, expected.ExecutionReason = r.RepeatIndex, r.Attempt, r.ExecutionReason
	expected.TracePath, expected.TraceSHA256, expected.DurationMs = r.TracePath, r.TraceSHA256, r.DurationMs
	if !reflect.DeepEqual(expected, r) {
		return fmt.Errorf("inconsistent result for %s", r.TracePath)
	}
	return nil
}

func (h *history) commit(cfg Config, f *os.File, item completedCase) error {
	s := &h.slots[item.index]
	n, why := s.next()
	r := item.result
	if r.ID == "" {
		r = EvaluateCase(s.Case, item.trace, cfg.SkillName)
	}
	r.RepeatIndex, r.Attempt, r.ExecutionReason = s.Round, n, why
	r.DurationMs = item.elapsed
	name := traceName(s.Case.ID, s.Round, n)
	r.TracePath = "traces/" + name
	data, err := json.MarshalIndent(item.trace, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	r.TraceSHA256 = evalrun.Digest(data)
	write := func(w io.Writer) error { _, err := w.Write(data); return err }
	if err := evalrun.Atomic(filepath.Join(h.dir, r.TracePath), write); err != nil {
		return err
	}
	if cfg.Runner != "replay" && cfg.TracesDir != "" {
		if err := evalrun.Atomic(filepath.Join(cfg.TracesDir, cfg.RunID, name), write); err != nil {
			return err
		}
	}
	if err := json.NewEncoder(f).Encode(r); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	h.add(s, r)
	printCaseLine(r)
	return nil
}
