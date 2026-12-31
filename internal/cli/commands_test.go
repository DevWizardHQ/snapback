package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
)

func TestJobCommands(t *testing.T) {
	w := newWorld(t)
	w.ready()
	file := filepath.Join(w.Home, "ran")
	w.ok("job", "edit", "shop", "--run-before", "echo before >> "+file, "--run-after-success", "echo good >> "+file,
		"--run-after-failure", "echo bad", "--run-always", "echo hello; echo always >> "+file, "--run-minutes", "5")
	want := config.Commands{Before: "echo before >> " + file, Success: "echo good >> " + file, Failure: "echo bad", Always: "echo hello; echo always >> " + file, Minutes: 5}
	if got := w.job("shop").Commands; got != want {
		t.Errorf("got %+v", got)
	}
	w.ok("backup")
	if b, _ := os.ReadFile(file); string(b) != "before\ngood\nalways\n" {
		t.Errorf("got %q", b)
	}
	if r := w.ok("logs"); !strings.Contains(r.out, "hello") {
		t.Errorf("the output is not in the log: %s", r.out)
	}
	w.ok("job", "edit", "shop", "--run-before", "", "--run-after-success", "", "--run-after-failure", "", "--run-always", "", "--run-minutes", "0")
	if got := w.job("shop").Commands; got != (config.Commands{}) {
		t.Errorf("got %+v", got)
	}
}

func TestImportAsksAboutCommands(t *testing.T) {
	w := newWorld(t)
	w.ready()
	w.ok("job", "edit", "shop", "--run-before", "touch /tmp/x")
	file := filepath.Join(w.Home, "settings.toml")
	w.ok("config", "export", file)
	w.ok("job", "edit", "shop", "--run-before", "")
	r := w.do(nil, "config", "import", file, "--yes")
	if r.code != 2 || !strings.Contains(r.err, "touch /tmp/x") || !strings.Contains(r.err, "--allow-commands") || w.job("shop").Commands.Any() {
		t.Errorf("got %+v", r)
	}
	w.tty = true
	if r := w.do(typed("n"), "config", "import", file, "--yes"); r.code == 0 || w.job("shop").Commands.Any() {
		t.Errorf("got %+v", r)
	}
	if r := w.do(typed("y"), "config", "import", file, "--yes"); r.code != 0 || !w.job("shop").Commands.Any() {
		t.Errorf("got %+v", r)
	}
	w.tty = false
	w.ok("config", "import", file, "--yes")
	w.ok("job", "edit", "shop", "--run-before", "")
	w.ok("config", "import", file, "--yes", "--allow-commands")
	if !w.job("shop").Commands.Any() {
		t.Error("the command was not imported")
	}
}
