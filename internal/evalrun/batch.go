package evalrun

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var nowFunc = time.Now

func Digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

var safeName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)

func ValidID(id string) bool {
	return safeName.MatchString(id) && filepath.IsLocal(id) && !strings.HasSuffix(id, ".")
}

// Manifest contains no raw credentials, API URLs or shell templates.
type Manifest struct {
	Version         int           `json:"version"`
	Runner          string        `json:"runner"`
	Model           string        `json:"model"`
	Commit          string        `json:"git_commit,omitempty"`
	Dataset         string        `json:"dataset_sha256"`
	Skill           string        `json:"skill_sha256,omitempty"`
	SkillVersion    string        `json:"skill_version,omitempty"`
	SkillName       string        `json:"skill_name"`
	Cases           []string      `json:"cases"`
	Mock            bool          `json:"mock_kb_server"`
	Timeout         time.Duration `json:"timeout_ns"`
	MaxTurns        int           `json:"max_turns"`
	Sandbox         string        `json:"codex_sandbox"`
	SkipPermissions bool          `json:"agy_skip_permissions"`
	SkipJudge       bool          `json:"skip_judge,omitempty"`
	JudgeRunner     string        `json:"judge_runner,omitempty"`
	JudgeModel      string        `json:"judge_model,omitempty"`
	JudgePrompt     string        `json:"judge_prompt_sha256,omitempty"`
	Settings        string        `json:"settings_sha256"`
}

func OpenBatch(root, id string, resume bool, manifest Manifest) (string, error) {
	if id == "" && resume {
		return "", errors.New("--resume requires --run-id")
	}
	if resume {
		if !ValidID(id) {
			return "", fmt.Errorf("invalid run id %q", id)
		}
		dir := filepath.Join(root, id)
		config := filepath.Join(dir, "config.json")
		raw, err := os.ReadFile(config)
		if err != nil {
			return "", fmt.Errorf("resume: %w", err)
		}
		var previous Manifest
		if err := json.Unmarshal(raw, &previous); err != nil {
			return "", err
		}
		a, _ := json.Marshal(previous)
		b, _ := json.Marshal(manifest)
		if !bytes.Equal(a, b) {
			return "", errors.New("resume configuration mismatch: verify dataset, cases, skill, runner, source and options")
		}
		return dir, nil
	}

	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}

	var dir string
	if id == "" {
		var err error
		dir, err = createSequentialBatchDir(root, manifest.Runner)
		if err != nil {
			return "", err
		}
	} else {
		if !ValidID(id) {
			return "", fmt.Errorf("invalid run id %q", id)
		}
		dir = filepath.Join(root, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			return "", fmt.Errorf("create batch (use --resume for an existing run): %w", err)
		}
	}
	if err := WriteJSON(filepath.Join(dir, "config.json"), manifest); err != nil {
		return "", err
	}
	return dir, nil
}

// createSequentialBatchDir allocates the next daily sequence number across all
// runners under root (format: YYYYMMDD-NN-<runner>) and atomically creates its
// directory.
func createSequentialBatchDir(root, runner string) (string, error) {
	date := nowFunc().Format("20060102")
	seq, err := nextDailySeq(root, date)
	if err != nil {
		return "", err
	}
	for {
		id := fmt.Sprintf("%s-%02d-%s", date, seq, runner)
		if !ValidID(id) {
			return "", fmt.Errorf("invalid run id %q", id)
		}
		dir := filepath.Join(root, id)
		err := os.Mkdir(dir, 0700)
		if err == nil {
			return dir, nil
		}
		if errors.Is(err, os.ErrExist) {
			seq++
			continue
		}
		return "", fmt.Errorf("create batch: %w", err)
	}
}

func nextDailySeq(root, date string) (int, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, err
	}
	prefix := date + "-"
	maxSeq := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		seqPart, _, _ := strings.Cut(rest, "-")
		if seq, ok := parseDailySeq(seqPart); ok && seq > maxSeq {
			maxSeq = seq
		}
	}
	return maxSeq + 1, nil
}

func parseDailySeq(s string) (int, bool) {
	// Keep 1..4 digit sequence numbers and ignore legacy HHMMSS(.nnnnnnnnn) timestamps.
	if len(s) == 0 || len(s) > 4 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func WriteJSON(path string, v any) error {
	return Atomic(path, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	})
}

func Atomic(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".eval-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// ReadJournal ignores only the uncommitted trailing fragment of an interrupted
// append. A damaged committed line must never be silently skipped.
func ReadJournal[T any](path string, visit func(T) error) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var item T
		if err := json.Unmarshal(line, &item); err != nil {
			return fmt.Errorf("results line %d: %w", n, err)
		}
		if err := visit(item); err != nil {
			return fmt.Errorf("results line %d: %w", n, err)
		}
	}
}
