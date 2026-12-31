package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func shopUI(t *testing.T) *uiTest {
	t.Helper()
	w := testkit.New(t)
	setUp(t, w)
	return newUI(t, w).wait("shop")
}

func lastRun(t *testing.T, w *testkit.World) state.Run {
	t.Helper()
	runs, err := state.Last(w.Paths(), "shop", 1)
	must(t, err)
	if len(runs) == 0 {
		t.Fatal("no run was recorded")
	}
	return runs[0]
}

func TestBackupFromDashboard(t *testing.T) {
	u := shopUI(t)
	u.press("b").wait("✓ complete backup shop_", " B", "upload")
	u.press("enter").wait("✓ today")
	if len(u.w.Objects()) != 2 {
		t.Errorf("bucket: %v", u.w.Objects())
	}
	log, _ := os.ReadFile(filepath.Join(u.w.Paths().LogDir, "snapback.log"))
	if !strings.Contains(string(log), "complete backup shop_") {
		t.Errorf("log: %s", log)
	}
}

func TestPartialBackupIsNotGreen(t *testing.T) {
	w := testkit.New(t)
	w.DB.Fail["dump shop"] = errors.New("broken table")
	setUp(t, w)
	u := newUI(t, w).wait("shop")
	u.press("b").wait("! partial backup", "db/shop", "broken table").never("✓ complete")
	u.press("enter").wait("! partial").never("✓ today")
}

func TestFailedBackupShowsReason(t *testing.T) {
	u := shopUI(t)
	u.w.BreakStorage(errors.New("access denied for db-secret"))
	u.press("b").wait("✗", "access denied")
}

// blocked lets a storage call wait until it is cancelled or released.
func blocked(w *testkit.World, call string) (reached, release chan struct{}) {
	reached, release = make(chan struct{}), make(chan struct{})
	w.Store.Hook(func(ctx context.Context, c string) error {
		if !strings.HasPrefix(c, call) {
			return nil
		}
		close(reached)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	})
	return reached, release
}

func TestStopBackup(t *testing.T) {
	var sent atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer hook.Close()
	w := testkit.New(t)
	m := setUp(t, w)
	must(t, m.SaveChannel(context.Background(), config.Channel{Name: "ops", Type: "webhook"}, hook.URL))
	sent.Store(0)
	reached, _ := blocked(w, "upload")
	u := newUI(t, w).wait("shop").press("b")
	<-reached
	u.wait("█░", "% ", "esc Stop").press("esc").wait("Stop this backup?").press("y").wait("! stopped")
	workIsEmpty(t, w)
	if r := lastRun(t, w); r.Result != "failed" || sent.Load() != 1 {
		t.Errorf("got %+v, %d messages", r, sent.Load())
	}
	if len(w.Objects()) != 0 {
		t.Errorf("bucket: %v", w.Objects())
	}
	w.FixStorage()
	u.press("enter").wait("✗ failed").press("b").wait("✓ complete backup")
}

func TestStopNeedsAnswer(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	reached, release := blocked(w, "upload")
	u := newUI(t, w).wait("shop").press("b")
	<-reached
	u.press("esc").wait("Stop this backup?").press("n")
	w.FixStorage()
	close(release)
	u.wait("✓ complete backup")
}

func TestWaitsForOtherRun(t *testing.T) {
	u := shopUI(t)
	unlock, err := state.Lock(context.Background(), u.w.Paths(), nil)
	must(t, err)
	u.press("b").wait("waiting for another run to finish")
	unlock()
	u.wait("✓ complete backup")
}

func TestManyWarnings(t *testing.T) {
	u := newUI(t, testkit.New(t), func(e *env) screen {
		return newRun(e, "shop › Backup", "", func(context.Context) (outcome, error) {
			var o outcome
			for i := range 500 {
				o.Warnings = append(o.Warnings, fmt.Sprintf("file %d changed\x1b[2J while it was read", i))
			}
			o.Lines = []string{warn("done")}
			return o, nil
		})
	})
	u.wait("! done", "file 0 changed").press("end").wait("file 19 changed", "and 480 more, see the log").never("file 20 changed")
}

func TestDisabledJobCannotRun(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	must(t, m.DisableJob(context.Background(), "shop"))
	u := newUI(t, w).wait("– disabled").press("b").wait("shop is disabled", "e enables it")
	u.press("down").gone("e enables it")
	addJob(t, w, m, "new", func(ch *manage.JobChange) { ch.Unproven = true })
	newUI(t, w).wait("– password not confirmed").press("b").wait("not confirmed", "e ")
}

func TestStepsAreGrouped(t *testing.T) {
	got := stepLines([]engine.Step{{Phase: "check", Item: "waiting for another run to finish"}, {Phase: "check", Item: "storage"},
		{Phase: "dump", Item: "shop", Total: 2}, {Phase: "dump", Item: "bl\nog", Done: 1, Total: 2},
		{Phase: "upload", Item: "a.age", Done: 50, Total: 200}}, false, 80)
	text := colour.ReplaceAllString(strings.Join(got, "\n"), "")
	for _, want := range []string{"✓ check", "storage", "✓ dump", "shop, bl·og", "▸ upload", "25%", "50 B of 200 B"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing from\n%s", want, text)
		}
	}
	if strings.Contains(text, "waiting") || len(got) != 4 {
		t.Errorf("got\n%s", text)
	}
}

func TestTwoKeysStartOneBackup(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	u := newUI(t, w).wait("shop")
	u.typeText("bb").wait("complete backup").press("enter").wait("KEPT")
	if n := w.DB.Count("dump"); n != 1 {
		t.Errorf("%d dumps", n)
	}
}

func TestEveryWarningIsLogged(t *testing.T) {
	u := newUI(t, testkit.New(t), func(e *env) screen {
		must(t, e.m.Eng.Paths.Ensure())
		return newRun(e, "shop › Backup", "", func(context.Context) (outcome, error) {
			for i := range 25 {
				e.tasks.step(engine.Step{Phase: "warning", Item: fmt.Sprintf("file %d changed", i)})
			}
			return outcome{Lines: []string{warn("done")}}, nil
		})
	})
	u.wait("! done", "file 0 changed").press("end").wait("file 19 changed", "and 5 more, see the log").never("file 20 changed")
	lines, err := u.m.Log.Tail(100)
	must(t, err)
	if n := strings.Count(strings.Join(lines, "\n"), "Warning: file "); n != 25 {
		t.Errorf("%d warnings are in the log:\n%s", n, strings.Join(lines, "\n"))
	}
}
