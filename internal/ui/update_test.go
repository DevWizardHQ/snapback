package ui

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

type releasedUI struct {
	*uiTest
	program string
	github  *testkit.GitHub
}

// release sets the version of this program, and makes the managers of the test use GitHub's stand-in.
func release(t *testing.T, w *testkit.World, version string, on ...testkit.Release) (string, *testkit.GitHub) {
	t.Helper()
	program := filepath.Join(w.Home, "bin", "snapback")
	must(t, os.MkdirAll(filepath.Dir(program), 0o755))
	must(t, os.WriteFile(program, []byte(testkit.Program(version)), 0o755))
	g := testkit.NewGitHub(t, on...)
	old := engine.Version
	engine.Version = version
	prepare = func(m *manage.Manager) { m.Self, m.Updates.API, m.Updates.Site = program, g.URL, g.URL }
	t.Cleanup(func() { engine.Version, prepare = old, func(*manage.Manager) {} })
	return program, g
}

func newReleased(t *testing.T, version string, on ...testkit.Release) *releasedUI {
	t.Helper()
	w := testkit.New(t)
	setUp(t, w)
	program, g := release(t, w, version, on...)
	return &releasedUI{newUI(t, w), program, g}
}

func (u *releasedUI) runs(version string) {
	u.t.Helper()
	b, err := os.ReadFile(u.program)
	must(u.t, err)
	if !strings.Contains(string(b), version) {
		u.t.Errorf("installed: %s, want %s", b, version)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(u.program), ".*")); len(left) > 0 {
		u.t.Errorf("left %v", left)
	}
}

var better = testkit.Release{Version: "2.0.1", Notes: "## Fixes\n* 1a2b3c4 fix: restore keeps the old data"}

func TestUpdateScreen(t *testing.T) {
	u := newReleased(t, "2.0.0", better)
	u.press("u").wait("Installed 2.0.0", "New 2.0.1, published 2027-01-12", "Fixes", "· fix: restore keeps the old data", "enter Update").never("1a2b3c4", "##")
	u.press("enter").wait("✓ Snapback 2.0.1 is installed", "r Restart")
	u.runs("2.0.1")
	u.press("enter", "esc").wait("KEPT").never("is available").press("u").wait("Installed 2.0.1", "still runs version 2.0.0")
	u.p.Send(tea.KeyPressMsg{Code: 'r', Text: "r"})
	select {
	case err := <-u.end:
		u.end <- err
	case <-time.After(10 * time.Second):
		t.Fatal("did not end")
	}
	if !u.r.restart {
		t.Error("does not ask for a restart")
	}
}

// restarting is a screen that asks for the restart at once.
type restarting struct{ pager }

func (*restarting) Init() tea.Cmd { return restart.cmd }

func TestRunAsksForRestart(t *testing.T) {
	w := testkit.New(t)
	r := newRoot(context.Background(), newManager(t, w))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r.stack = []screen{&restarting{pager{title: "Restart"}}}
	if err := run(ctx, r, nil, io.Discard); !errors.Is(err, ErrRestart) {
		t.Errorf("got %v", err)
	}
}

func TestUpdateScreenStates(t *testing.T) {
	t.Run("newest", func(t *testing.T) {
		u := newReleased(t, "2.0.1", better)
		u.press("u").wait("2.0.1 is the newest version").never("enter Update")
		u.github.Fail(errors.New("down"))
		u.press("esc").wait("KEPT").press("u").wait("✗ GitHub answered 500", "ctrl+r Read again").never("enter Update")
		u.github.Hook(nil)
		u.press("ctrl+r").wait("is the newest version").press("esc").wait("KEPT")
	})
	t.Run("own build", func(t *testing.T) {
		newReleased(t, "2.0.0-dev", better).press("u").wait("not installed from a release").press("esc").wait("KEPT")
	})
	t.Run("no rights", func(t *testing.T) {
		u := newReleased(t, "2.0.0", better)
		must(t, os.Chmod(filepath.Dir(u.program), 0o500))
		u.press("u").wait("New 2.0.1").press("enter").wait("✗", "run it with sudo")
		must(t, os.Chmod(filepath.Dir(u.program), 0o700))
		u.runs("2.0.0")
	})
}

func TestNotesAreHarmless(t *testing.T) {
	u := newReleased(t, "2.0.0", testkit.Release{Version: "2.0.1", Notes: "a\x1b[2Jb\r\n" + strings.Repeat("* line\n", 500) + "* the end"})
	u.press("u").wait("a·[2Jb").press("end").wait("the end").press("enter").wait("is installed")
}

func TestGoBack(t *testing.T) {
	u := newReleased(t, "2.0.0", better)
	u.press("u").wait("New 2.0.1").never("Go back").press("enter").wait("is installed").press("enter").wait("p Go back to 2.0.0")
	u.press("p").wait("Version 2.0.0 comes back", "settings stay as they are").press("n")
	u.runs("2.0.1")
	u.press("p", "y").wait("✓ Snapback 2.0.0 is installed", "r Restart")
	u.runs("2.0.0")
}

func TestDailyNotice(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	_, g := release(t, w, "2.0.0", better)
	requests := func(t *testing.T, want int) {
		t.Helper()
		if n := g.Count("releases"); n != want {
			t.Errorf("%d requests, want %d", n, want)
		}
	}
	for _, name := range []string{"first", "same day"} {
		t.Run(name, func(t *testing.T) {
			newUI(t, w).wait("Version 2.0.1 is available: press u")
			requests(t, 1)
		})
	}
	t.Run("next day", func(t *testing.T) {
		same := prepare
		prepare = func(m *manage.Manager) {
			same(m)
			m.Eng.Now = func() time.Time { return time.Now().Add(25 * time.Hour) }
		}
		defer func() { prepare = same }()
		newUI(t, w).until("no second request", func(string) bool { return g.Count("releases") == 2 }).wait("is available")
	})
	engine.Version = "2.0.1"
	t.Run("installed", func(t *testing.T) { newUI(t, w).wait("KEPT").never("is available") })
}

func TestNoNotice(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	_, g := release(t, w, "2.0.0", better)
	g.Fail(errors.New("down"))
	u := newUI(t, w)
	u.until("no request", func(string) bool { return g.Count("releases") == 1 }).never("available", "500")
}

func TestSlowNoticeDisturbsNothing(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	_, g := release(t, w, "2.0.0", better)
	end := make(chan struct{})
	g.Hook(func(ctx context.Context, _ string) error {
		select {
		case <-end:
		case <-ctx.Done():
		}
		return nil
	})
	u := newUI(t, w)
	u.press("b").wait("✓ complete backup").press("enter").wait("KEPT").never("available")
	close(end)
	u.wait("Version 2.0.1 is available")
}

func TestStopDownload(t *testing.T) {
	u := newReleased(t, "2.0.0", better)
	u.press("u").wait("New 2.0.1")
	reached := make(chan struct{})
	u.github.Hook(func(ctx context.Context, what string) error {
		if strings.HasSuffix(what, ".tar.gz") {
			close(reached)
			<-ctx.Done()
		}
		return nil
	})
	u.press("enter")
	<-reached
	u.press("esc").wait("Stop the update?").press("y").wait("stopped")
	u.runs("2.0.0")
}
