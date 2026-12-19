package evalrun

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"ccnu-kb-cli/cmd"
	"ccnu-kb-cli/internal/output"
	"github.com/spf13/cobra"
)

// RunKB uses the real command tree. Validate the original flags first, then
// pin the destination before any command constructs its client.
func RunKB(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, mock string) int {
	app := &cmd.App{In: in, Out: out, ErrOut: errOut}
	root := cmd.NewRootCmd(app)
	root.SetArgs(args)
	if mock != "" {
		u, err := url.Parse(mock)
		if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() {
			fmt.Fprintln(errOut, "invalid mock endpoint")
			return 1
		}
		validate := root.PersistentPreRunE
		root.PersistentPreRunE = func(c *cobra.Command, args []string) error {
			if err := validate(c, args); err != nil {
				return err
			}
			app.Opts.BaseURL = mock
			return nil
		}
	}
	if err := root.ExecuteContext(ctx); err != nil {
		e := cmd.ResolveExitError(err)
		if !e.Silent {
			_ = output.WriteJSON(errOut, output.ErrorEnvelope{OK: false, Error: e.Payload}, app.Opts.Pretty)
		}
		return e.Code
	}
	return 0
}

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "kbctl.exe"
	}
	return "kbctl"
}

// The mock CLI is a copy of the driver in a private per-case directory.
// Read its endpoint from the sibling file even if a runner filters env vars.
func MockCLI() (int, bool) {
	exe, err := os.Executable()
	if err != nil || filepath.Base(exe) != binaryName() {
		return 0, false
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), ".mock-url"))
	if err != nil || len(data) == 0 {
		fmt.Fprintln(os.Stderr, "missing mock endpoint")
		return 1, true
	}
	return RunKB(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, string(data)), true
}

// Populate copies a small source snapshot, excluding symlinks, local
// credentials, other cases' output and the evaluation dataset.
func Populate(src, dst, skillPath, mock string) error {
	err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		top, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if entry.IsDir() {
			if top != "cmd" && top != "internal" && top != "skills" {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if rel != "README.md" && rel != "go.mod" && rel != "go.sum" && filepath.Ext(rel) != ".go" && !(top == "skills" && filepath.Ext(rel) == ".md") && rel != skillPath {
			return nil
		}
		return copyFile(path, filepath.Join(dst, rel), 0600)
	})
	if err != nil {
		return err
	}
	bin := filepath.Join(dst, binaryName())
	if mock != "" {
		if err := os.WriteFile(filepath.Join(dst, ".mock-url"), []byte(mock), 0600); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return copyFile(exe, bin, 0700)
	}
	original := filepath.Join(src, binaryName())
	if info, err := os.Lstat(original); err == nil && info.Mode().IsRegular() {
		return copyFile(original, bin, 0700)
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Environment deliberately excludes provider credentials and unrelated secrets.
func Environment(dir, mock string) []string {
	env := []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")}
	for _, key := range strings.Fields("HOME USER USERPROFILE HOMEDRIVE HOMEPATH APPDATA LOCALAPPDATA SYSTEMROOT WINDIR COMSPEC PATHEXT TEMP TMP TMPDIR LANG LC_ALL TERM CODEX_HOME CCNU_KB_TIMEOUT CCNU_KB_FORMAT") {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	if mock == "" {
		mock = os.Getenv("CCNU_KB_BASE_URL")
	}
	if mock != "" {
		env = append(env, "CCNU_KB_BASE_URL="+mock)
	}
	return env
}
