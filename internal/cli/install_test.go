package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/testkit"
	"github.com/DevWizardHQ/snapback/internal/ui"
	"github.com/DevWizardHQ/snapback/internal/update"
)

// released has version 2.0.0 in ~/bin, and 2.0.1 to update to.
func released(t *testing.T) (w *world, program string, g *testkit.GitHub) {
	t.Helper()
	w = newWorld(t)
	program = filepath.Join(w.Home, "bin", "snapback")
	must(t, os.MkdirAll(filepath.Dir(program), 0o755))
	must(t, os.WriteFile(program, []byte(testkit.Program("2.0.0")), 0o755))
	g = testkit.NewGitHub(t, testkit.Release{Version: "2.0.1", Notes: "better\x1b[2J restore"})
	version := engine.Version
	engine.Version = "2.0.0"
	newManager = func(e *engine.Engine) (*manage.Manager, error) {
		m, err := manage.New(e)
		if err == nil {
			m.Binary, m.Self, m.Updates.API, m.Updates.Site = program, program, g.URL, g.URL
		}
		return m, err
	}
	t.Cleanup(func() { engine.Version, newManager = version, manage.New })
	return w, program, g
}

func contains(t *testing.T, file, text string) {
	t.Helper()
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), text) {
		t.Errorf("%s: %q, %v; want %q", file, b, err, text)
	}
}

func TestUpdateCommand(t *testing.T) {
	w, program, _ := released(t)
	w.tty = true
	if r := w.ok("update", "--check"); !strings.Contains(r.out, "2.0.1") || !strings.Contains(r.out, "better·[2J restore") {
		t.Errorf("got %+v", r)
	}
	if r := w.do(typed("n"), "update"); r.code != 1 || !strings.Contains(r.err, "nothing was changed") {
		t.Errorf("got %+v", r)
	}
	contains(t, program, "2.0.0")
	if r := w.do(typed("y"), "update"); r.code != 0 || !strings.Contains(r.out, "2.0.1 is installed") {
		t.Errorf("got %+v", r)
	}
	contains(t, program, "2.0.1")
	engine.Version = "2.0.1"
	if r := w.ok("upgrade", "--yes"); !strings.Contains(r.out, "2.0.1 is the newest version") {
		t.Errorf("got %+v", r)
	}
	engine.Version = "2.0.0-dev"
	if r := w.do(nil, "update", "--yes"); r.code != 1 || !strings.Contains(r.err, "not installed from a release") {
		t.Errorf("got %+v", r)
	}
}

func TestUpdateWithoutTerminal(t *testing.T) {
	w, program, g := released(t)
	if r := w.do(nil, "update"); r.code != 2 || !strings.Contains(r.err, "--yes") {
		t.Errorf("got %+v", r)
	}
	contains(t, program, "2.0.0")
	g.Fail(errors.New("down"))
	if r := w.do(nil, "update", "--yes"); r.code != 1 || !strings.Contains(r.err, "answered 500") {
		t.Errorf("got %+v", r)
	}
	g.Hook(nil)
	w.ok("update", "--yes")
	contains(t, program, "2.0.1")
}

func TestRollbackCommand(t *testing.T) {
	w, program, _ := released(t)
	if r := w.do(nil, "rollback", "--yes"); r.code != 1 || !strings.Contains(r.err, "no earlier version") {
		t.Errorf("got %+v", r)
	}
	w.ready()
	w.ok("update", "--yes")
	engine.Version = "2.0.1"
	w.tty = true
	if r := w.do(typed("n"), "rollback"); r.code != 1 || !strings.Contains(r.err, "2.0.0") || !strings.Contains(r.err, "settings stay as they are") {
		t.Errorf("got %+v", r)
	}
	b, err := os.ReadFile(w.Paths().Config())
	must(t, err)
	must(t, os.WriteFile(filepath.Join(w.Paths().Previous(), "info.json"), []byte(`{"version":"2.0.0","settings":0,"when":"2027-01-01T00:00:00Z"}`), 0o600))
	if r := w.do(typed("n"), "rollback"); r.code != 1 || !strings.Contains(r.err, "cannot read the present settings") || !strings.Contains(r.err, "2027-01-01") {
		t.Errorf("got %+v", r)
	}
	contains(t, w.Paths().Config(), string(b))
	contains(t, program, "2.0.1")
	if r := w.do(typed("y"), "rollback"); r.code != 0 || !strings.Contains(r.out, "2.0.0 is installed") || !strings.Contains(r.out, "config.toml.2.0.1") {
		t.Errorf("got %+v", r)
	}
	contains(t, program, "2.0.0")
}

func TestUninstallCommand(t *testing.T) {
	w, program, _ := released(t)
	w.ready()
	if r := w.do(nil, "uninstall"); r.code != 2 || !strings.Contains(r.err, "--yes") {
		t.Errorf("got %+v", r)
	}
	if r := w.do(nil, "uninstall", "--delete-settings", "--yes"); r.code != 2 || !strings.Contains(r.err, "terminal") {
		t.Errorf("got %+v", r)
	}
	w.tty = true
	if r := w.do(typed("wrong"), "uninstall", "--delete-settings"); r.code != 1 || !strings.Contains(r.err, "backup passwords") {
		t.Errorf("got %+v", r)
	}
	contains(t, program, "2.0.0")
	w.Settings()
	if r := w.do(typed("y"), "uninstall"); r.code != 0 || !strings.Contains(r.out, w.Paths().ConfigDir) {
		t.Errorf("got %+v", r)
	}
	if _, err := os.Stat(program); err == nil {
		t.Error("the program is still there")
	}
	w.Settings()
	must(t, os.WriteFile(program, []byte(testkit.Program("2.0.0")), 0o755))
	if r := w.do(typed("web"), "uninstall", "--delete-settings"); r.code != 0 {
		t.Errorf("got %+v", r)
	}
	if _, err := os.Stat(w.Paths().ConfigDir); err == nil {
		t.Error("the settings are still there")
	}
}

func TestSelfInstallCommand(t *testing.T) {
	w, _, _ := released(t)
	dir := filepath.Join(w.Home, "other")
	if r := w.ok("self-install", dir); r.out != filepath.Join(dir, "snapback")+"\n" {
		t.Errorf("got %+v", r)
	}
	if r := w.do(nil, "self-install"); r.code != 2 {
		t.Errorf("got %+v", r)
	}
}

func TestSelfInstallSaysThatItWaits(t *testing.T) {
	w, _, _ := released(t)
	dir := filepath.Join(w.Home, "other")
	must(t, os.MkdirAll(dir, 0o755))
	self, err := os.Executable()
	must(t, err)
	must(t, update.CopyFile(self, filepath.Join(dir, "snapback"), 0o755))
	unlock, err := state.Lock(context.Background(), w.Paths(), nil)
	must(t, err)
	time.AfterFunc(time.Second, func() { unlock() })
	if r := w.ok("self-install", dir); !strings.Contains(r.err, engine.Waiting) {
		t.Errorf("got %+v", r)
	}
}

func TestSudoHint(t *testing.T) {
	for _, c := range []struct {
		root bool
		user string
		self string
		want string
	}{{true, "ann", "/b/snapback", "sudo snapback rollback"}, {true, "", "/b/snapback", "snapback rollback"}, {false, "", "/b/snapback", "snapback rollback"},
		{true, "ann", "/b/snapback-v2", "sudo snapback-v2 rollback"}} {
		t.Setenv("SUDO_USER", c.user)
		a := &app{m: &manage.Manager{Self: c.self}, eng: &engine.Engine{Paths: paths.Paths{Root: c.root}}}
		if got := a.typed("rollback"); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestMissingToolsCommand(t *testing.T) {
	w := newWorld(t)
	w.Run.Lack("crontab", "pg_dump")
	r := w.ok("missing-tools", "postgresql")
	if want := "crontab is not installed. Install it with: sudo apt-get update && sudo apt-get install -y cron\npg_dump is not installed. Install it with: "; !strings.HasPrefix(r.out, want) {
		t.Errorf("got %s", r.out)
	}
}

func TestUIStartsAgain(t *testing.T) {
	w, program, _ := released(t)
	w.tty = true
	t.Setenv("TERM", "xterm")
	oldUI, oldStart, started := openUI, startAgain, ""
	t.Cleanup(func() { openUI, startAgain = oldUI, oldStart })
	openUI = func(context.Context, *manage.Manager, io.Reader, io.Writer) error { return ui.ErrRestart }
	startAgain = func(p string) error { started = p; return nil }
	if w.ok(); started != program {
		t.Errorf("started %q", started)
	}
}
