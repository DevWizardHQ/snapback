package state

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/paths"
)

var ctx = context.Background()

func testPaths(t *testing.T) paths.Paths {
	t.Helper()
	p := paths.Resolve(501, t.TempDir())
	must(t, p.Ensure())
	return p
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLockWaitsThenRuns(t *testing.T) {
	p := testPaths(t)
	unlock, err := Lock(ctx, p, nil)
	must(t, err)
	waited, got := make(chan bool, 5), make(chan error, 1)
	go func() {
		second, err := Lock(ctx, p, func() { waited <- true })
		if err == nil {
			second()
		}
		got <- err
	}()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("waiting was not reported")
	}
	select {
	case <-got:
		t.Fatal("two runs at once")
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	must(t, <-got)
	if len(waited) != 0 {
		t.Error("waiting was reported more than once")
	}
}

func TestLockCanBeCancelled(t *testing.T) {
	p := testPaths(t)
	unlock, err := Lock(ctx, p, nil)
	must(t, err)
	defer unlock()
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := Lock(short, p, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

func TestLockReleasedWhenProcessDies(t *testing.T) {
	if home := os.Getenv("SNAPBACK_LOCK_HELPER"); home != "" {
		_, err := Lock(ctx, paths.Resolve(501, home), nil)
		must(t, err)
		must(t, os.WriteFile(filepath.Join(home, "ready"), nil, 0o600))
		time.Sleep(time.Minute)
		return
	}
	home := t.TempDir()
	p := paths.Resolve(501, home)
	must(t, p.Ensure())
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockReleasedWhenProcessDies$")
	cmd.Env = append(os.Environ(), "SNAPBACK_LOCK_HELPER="+home)
	must(t, cmd.Start())
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(filepath.Join(home, "ready")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	must(t, cmd.Process.Kill())
	_ = cmd.Wait()
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	unlock, err := Lock(short, p, nil)
	must(t, err)
	unlock()
}

func TestNewWorkRemovesLeftovers(t *testing.T) {
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "snapback-run-old", "sub"), 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "snapback-run-file"), nil, 0o600))
	must(t, os.Mkdir(filepath.Join(dir, "run-scripts"), 0o700))
	path, cleanup, err := NewWork(dir)
	must(t, err)
	st, err := os.Stat(path)
	must(t, err)
	if st.Mode().Perm() != 0o700 {
		t.Errorf("mode %o", st.Mode().Perm())
	}
	for name, want := range map[string]bool{"snapback-run-old": false, "snapback-run-file": true, "run-scripts": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s exists: %v", name, err == nil)
		}
	}
	cleanup()
	if _, err := os.Stat(path); err == nil {
		t.Error("cleanup left the folder")
	}
}

func TestHistorySurvivesTornLine(t *testing.T) {
	p := testPaths(t)
	must(t, Record(p, Run{Job: "shop", Result: "complete", ID: "1"}))
	must(t, Record(p, Run{Job: "blog", Result: "failed", ID: "2"}))
	f, err := os.OpenFile(historyFile(p), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, _ = f.WriteString(`{"job":"shop","res`)
	must(t, f.Close())
	must(t, Record(p, Run{Job: "shop", Result: "partial", ID: "3"}))
	got, err := Last(p, "shop", 5)
	must(t, err)
	if len(got) != 2 || got[0].ID != "3" || got[1].ID != "1" {
		t.Errorf("got %+v", got)
	}
	if st, _ := os.Stat(historyFile(p)); st.Mode().Perm() != 0o600 {
		t.Error("history is not private")
	}
}

func TestHistoryIsTrimmed(t *testing.T) {
	p := testPaths(t)
	old := historyLimit
	historyLimit = 5
	defer func() { historyLimit = old }()
	for i := 0; i < 12; i++ {
		must(t, Record(p, Run{Job: "shop"}))
	}
	if got, _ := Last(p, "", 100); len(got) != 5 {
		t.Errorf("kept %d", len(got))
	}
}

func TestLastWithoutHistory(t *testing.T) {
	if got, err := Last(testPaths(t), "x", 1); err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestFreeBytes(t *testing.T) {
	if n, err := FreeBytes(t.TempDir()); err != nil || n <= 0 {
		t.Errorf("got %d, %v", n, err)
	}
}

func TestHistoryKeepsLastOfRareJobs(t *testing.T) {
	p := testPaths(t)
	old := historyLimit
	historyLimit = 5
	defer func() { historyLimit = old }()
	for _, result := range []string{"complete", "complete", "failed"} {
		must(t, Record(p, Run{Job: "monthly", Result: result}))
	}
	for range 12 {
		must(t, Record(p, Run{Job: "hourly", Result: "complete"}))
	}
	got, _ := Last(p, "monthly", 100)
	if len(got) != 2 || got[0].Result != "failed" || got[1].Result != "complete" {
		t.Errorf("got %+v", got)
	}
}
