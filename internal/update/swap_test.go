package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/state"
)

func read(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	must(t, err)
	return string(b)
}

const (
	one = `echo ok 1.0.0 1`
	two = `echo ok 2.0.0 2`
)

// installed has version one with settings of format 1.
func installed(t *testing.T) Install {
	t.Helper()
	home := t.TempDir()
	in := Install{Paths: paths.Resolve(501, home), Binary: filepath.Join(home, "bin", "snapback"), Run: runner.New(runner.NewRedactor())}
	must(t, os.MkdirAll(filepath.Dir(in.Binary), 0o755))
	must(t, in.Paths.Ensure())
	script(t, filepath.Dir(in.Binary), "snapback", one)
	must(t, os.WriteFile(in.Paths.Config(), []byte("version = 1\nold = true\n"), 0o600))
	must(t, os.WriteFile(in.Paths.Secrets(), []byte("old = 'secret'\n"), 0o600))
	return in
}

func (in Install) next(t *testing.T, text string) string {
	return script(t, filepath.Dir(in.Binary), tempPrefix+"next", text)
}

func (in Install) has(t *testing.T, program, previous string) {
	t.Helper()
	if got := read(t, in.Binary); !strings.Contains(got, program) {
		t.Errorf("installed: %q, want %q", got, program)
	}
	s, err := in.Previous()
	must(t, err)
	if previous == "" && s != nil || previous != "" && (s == nil || s.Version != previous) {
		t.Errorf("previous: %+v, want %q", s, previous)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(in.Binary), ".*")); len(left) > 0 {
		t.Errorf("left %v", left)
	}
	if left, _ := filepath.Glob(in.Paths.Previous() + ".*"); len(left) > 0 {
		t.Errorf("left %v", left)
	}
}

func TestReplaceAndRollback(t *testing.T) {
	in := installed(t)
	in.has(t, one, "")
	must(t, in.Replace(ctx, in.next(t, two), "2.0.0"))
	in.has(t, two, "1.0.0")
	for _, f := range []string{"config.toml", "secrets.toml"} {
		if st, err := os.Stat(filepath.Join(in.Paths.Previous(), f)); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", f, st, err)
		}
	}
	for _, want := range [][2]string{{one, "2.0.0"}, {two, "1.0.0"}} {
		replaced, err := in.Rollback(ctx)
		must(t, err)
		if replaced {
			t.Error("the settings were replaced")
		}
		in.has(t, want[0], want[1])
	}
}

func TestRollbackWithoutPrevious(t *testing.T) {
	in := installed(t)
	if _, err := in.Rollback(ctx); err == nil || !strings.Contains(err.Error(), "no earlier version") {
		t.Errorf("got %v", err)
	}
}

func TestReplaceStopsBeforeSwap(t *testing.T) {
	in := installed(t)
	if err := in.Replace(ctx, in.next(t, "exit 1"), "2.0.0"); err == nil {
		t.Error("installed a program that fails")
	}
	in.has(t, one, "")

	stuck := in.Paths.Previous() + ".new"
	must(t, os.MkdirAll(filepath.Join(stuck, "folder"), 0o700))
	must(t, os.Chmod(stuck, 0o500))
	next := in.next(t, two)
	if err := in.Replace(ctx, next, "2.0.0"); err == nil {
		t.Error("the present version could not be kept, but was replaced")
	}
	must(t, os.Chmod(stuck, 0o700))
	must(t, os.RemoveAll(stuck))
	in.has(t, one, "")

	next = in.next(t, two)
	must(t, os.Chmod(filepath.Dir(in.Binary), 0o500))
	err := in.Replace(ctx, next, "2.0.0")
	must(t, os.Chmod(filepath.Dir(in.Binary), 0o700))
	if err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Errorf("got %v", err)
	}
	_ = os.Remove(next)
	in.has(t, one, "")
}

func TestReplacePutsBack(t *testing.T) {
	in := installed(t)
	must(t, in.Replace(ctx, in.next(t, `echo ok 1.5.0 1`), "1.5.0"))
	err := in.Replace(ctx, in.next(t, `case "$0" in */snapback) exit 1;; esac; `+two), "2.0.0")
	if err == nil || !strings.Contains(err.Error(), "the installed version stays") {
		t.Errorf("got %v", err)
	}
	in.has(t, "1.5.0", "1.0.0")
}

func TestReplaceWaitsForBackup(t *testing.T) {
	in := installed(t)
	unlock, err := state.Lock(ctx, in.Paths, nil)
	must(t, err)
	waited := false
	in.Waiting = func() {
		waited = true
		in.has(t, one, "")
		unlock()
	}
	next := filepath.Join(t.TempDir(), "next")
	must(t, os.Rename(in.next(t, two), next))
	must(t, in.Replace(ctx, next, "2.0.0"))
	if !waited {
		t.Error("did not wait")
	}
	in.has(t, two, "1.0.0")
}

func TestRollbackSettings(t *testing.T) {
	in := installed(t)
	must(t, in.Replace(ctx, in.next(t, two), "2.0.0"))
	must(t, os.WriteFile(in.Paths.Config(), []byte("version = 2\nnew = true\n"), 0o600))
	must(t, os.WriteFile(in.Paths.Secrets(), []byte("new = 'secret'\n"), 0o600))
	if lost, err := in.LosesSettings(); err != nil || !lost {
		t.Errorf("got %v, %v", lost, err)
	}
	replaced, err := in.Rollback(ctx)
	must(t, err)
	if !replaced || !strings.Contains(read(t, in.Paths.Config()), "old") || !strings.Contains(read(t, in.Paths.Secrets()), "old") {
		t.Errorf("replaced %v: %s", replaced, read(t, in.Paths.Config()))
	}
	for _, f := range []string{in.Paths.Config(), in.Paths.Secrets()} {
		if st, err := os.Stat(f + ".2.0.0"); err != nil || st.Mode().Perm() != 0o600 || !strings.Contains(read(t, f+".2.0.0"), "new") {
			t.Errorf("%s: %v, %v", f, st, err)
		}
	}
	in.has(t, one, "2.0.0")
}

func TestFailedRollbackKeepsSettings(t *testing.T) {
	in := installed(t)
	must(t, in.Replace(ctx, in.next(t, two), "2.0.0"))
	must(t, os.WriteFile(in.Paths.Config(), []byte("version = 2\nnew = true\n"), 0o600))
	script(t, in.Paths.Previous(), "snapback", "exit 1")
	if _, err := in.Rollback(ctx); err == nil {
		t.Error("went back to a program that fails")
	}
	if got := read(t, in.Paths.Config()); !strings.Contains(got, "new") {
		t.Errorf("settings: %s", got)
	}
	if _, err := os.Stat(in.Paths.Config() + ".2.0.0"); err == nil {
		t.Error("a second copy of the settings is left")
	}
	in.has(t, two, "1.0.0")
}

func TestBinaryBehindLink(t *testing.T) {
	in := installed(t)
	link := filepath.Join(t.TempDir(), "snapback")
	must(t, os.Symlink(in.Binary, link))
	target := in.Binary
	in.Binary = link
	must(t, in.Replace(ctx, script(t, filepath.Dir(target), "next", two), "2.0.0"))
	if to, err := os.Readlink(link); err != nil || to != target || !strings.Contains(read(t, target), two) {
		t.Errorf("got %s, %v", to, err)
	}
}
