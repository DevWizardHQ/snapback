package manage

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/testkit"
	"github.com/DevWizardHQ/snapback/internal/update"
)

const (
	v1Script = "#!/bin/bash\n# Snapback v1.0.2 - Database & Files Backup Tool\nset -eo pipefail\n"
	v1Cron   = "MAILTO=me\n0 4 * * * /usr/local/bin/snapback backup >> /x.log 2>&1\n"
)

// The tests get another home, where Go has no build cache.
var realEnv = os.Environ()

func putFile(t *testing.T, file, text string, mode fs.FileMode) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(file), 0o755))
	must(t, os.WriteFile(file, []byte(text), mode))
	must(t, os.Chmod(file, mode))
}

func buildReal(t *testing.T, file, version string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-ldflags", "-X github.com/DevWizardHQ/snapback/internal/engine.Version="+version, "-o", file, "../../cmd/snapback")
	cmd.Env = realEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// downloaded is a manager that runs from a folder of its own, as version 2.0.0.
func downloaded(t *testing.T) (*testkit.World, *Manager, string) {
	t.Helper()
	w, m := newManager(t)
	old := engine.Version
	engine.Version = "2.0.0"
	t.Cleanup(func() { engine.Version = old })
	m.Self = filepath.Join(w.Home, "download", "snapback")
	putFile(t, m.Self, testkit.Program("2.0.0"), 0o755)
	return w, m, filepath.Join(w.Home, "bin")
}

func only(t *testing.T, dir string, want ...string) {
	t.Helper()
	list, err := os.ReadDir(dir)
	must(t, err)
	var got []string
	for _, e := range list {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%s has %v, want %v", dir, got, want)
	}
}

func TestSelfInstall(t *testing.T) {
	ctx, real := context.Background(), filepath.Join(t.TempDir(), "snapback")
	buildReal(t, real, "1.9.0")
	t.Run("nothing", func(t *testing.T) {
		_, m, dir := downloaded(t)
		for range 2 {
			placed, err := m.SelfInstall(ctx, dir)
			must(t, err)
			if placed != filepath.Join(dir, "snapback") {
				t.Errorf("placed %s", placed)
			}
			holds(t, placed, "2.0.0")
			only(t, dir, "snapback")
			m.Self = placed
		}
	})
	t.Run("v2", func(t *testing.T) {
		_, m, dir := downloaded(t)
		must(t, os.MkdirAll(dir, 0o755))
		must(t, update.CopyFile(real, filepath.Join(dir, "snapback"), 0o755))
		placed, err := m.SelfInstall(ctx, dir)
		must(t, err)
		holds(t, placed, "2.0.0")
		only(t, dir, "snapback")
		if p, err := m.Previous(); err != nil || p == nil || p.Version != "1.9.0" {
			t.Errorf("kept %+v, %v", p, err)
		}
	})
	t.Run("the same v2", func(t *testing.T) {
		_, m, dir := downloaded(t)
		must(t, os.MkdirAll(dir, 0o755))
		must(t, update.CopyFile(real, m.Self, 0o755))
		must(t, update.CopyFile(real, filepath.Join(dir, "snapback"), 0o755))
		_, err := m.SelfInstall(ctx, dir)
		must(t, err)
		if p, err := m.Previous(); err != nil || p != nil {
			t.Errorf("kept %+v, %v", p, err)
		}
	})
	t.Run("v1", func(t *testing.T) {
		_, m, dir := downloaded(t)
		putFile(t, filepath.Join(dir, "snapback"), v1Script, 0o755)
		for range 2 {
			placed, err := m.SelfInstall(ctx, dir)
			must(t, err)
			if placed != filepath.Join(dir, "snapback-v2") {
				t.Errorf("placed %s", placed)
			}
		}
		holds(t, filepath.Join(dir, "snapback"), v1Script)
		only(t, dir, "snapback", "snapback-v2")
	})
	t.Run("foreign", func(t *testing.T) {
		for _, name := range []string{"snapback", "snapback-v2"} {
			_, m, dir := downloaded(t)
			putFile(t, filepath.Join(dir, "snapback"), v1Script, 0o755)
			putFile(t, filepath.Join(dir, name), "#!/bin/sh\necho something else\n", 0o755)
			_, err := m.SelfInstall(ctx, dir)
			wants(t, err, filepath.Join(dir, name)+" is not Snapback")
			holds(t, filepath.Join(dir, name), "something else")
		}
	})
	t.Run("a folder", func(t *testing.T) {
		_, m, dir := downloaded(t)
		must(t, os.MkdirAll(filepath.Join(dir, "snapback"), 0o755))
		_, err := m.SelfInstall(ctx, dir)
		wants(t, err, "is not Snapback")
	})
	t.Run("no rights", func(t *testing.T) {
		_, m, dir := downloaded(t)
		must(t, os.MkdirAll(dir, 0o500))
		_, err := m.SelfInstall(ctx, dir)
		wants(t, err, "sudo")
	})
}

// besideV1 has v1 in charge, and its settings imported by v2.
func besideV1(t *testing.T) (*testkit.World, *Manager, *V1, string) {
	t.Helper()
	ctx := context.Background()
	w, m, dir := downloaded(t)
	putFile(t, filepath.Join(dir, "snapback"), v1Script, 0o755)
	b, err := os.ReadFile("../v1/testdata/config.conf")
	must(t, err)
	putFile(t, filepath.Join(w.Home, ".snapback/config.conf"), string(b), 0o644)
	w.Run.Crontab = v1Cron
	placed, err := m.SelfInstall(ctx, dir)
	must(t, err)
	m.Self, m.Binary = placed, cronName(placed)
	in, err := m.FindV1(ctx, "")
	must(t, err)
	must(t, m.SaveV1(ctx, in, ""))
	return w, m, in, dir
}

func TestCronName(t *testing.T) {
	for file, want := range map[string]string{"/b/snapback-v2": "/b/snapback", "/b/snapback": "/b/snapback", "/b/other": "/b/other"} {
		if got := cronName(file); got != want {
			t.Errorf("%s: %s", file, got)
		}
	}
}

func TestV1StaysUntilSwitch(t *testing.T) {
	w, m, _, dir := besideV1(t)
	holds(t, filepath.Join(dir, "snapback"), v1Script)
	if w.Run.Crontab != v1Cron {
		t.Errorf("crontab:\n%s", w.Run.Crontab)
	}
	must(t, m.changeJob("main", func(j *config.Job) error { j.Enabled = true; return nil }))
	must(t, m.ApplySchedule(context.Background()))
	if !strings.Contains(w.Run.Crontab, filepath.Join(dir, "snapback-v2")+" backup") || !strings.HasPrefix(w.Run.Crontab, v1Cron) {
		t.Errorf("v2 jobs would start v1:\n%s", w.Run.Crontab)
	}
	must(t, os.Remove(filepath.Join(dir, "snapback")))
	must(t, m.ApplySchedule(context.Background()))
	if !strings.Contains(w.Run.Crontab, filepath.Join(dir, "snapback-v2")+" backup") {
		t.Errorf("v2 jobs would start a program that is gone:\n%s", w.Run.Crontab)
	}
}

func TestSwitchCommand(t *testing.T) {
	w, m, in, dir := besideV1(t)
	_, err := m.ActivateV1(context.Background(), in.Found)
	must(t, err)
	holds(t, filepath.Join(dir, "snapback"), "2.0.0")
	only(t, dir, "snapback")
	if m.Self != filepath.Join(dir, "snapback") {
		t.Errorf("runs from %s", m.Self)
	}
	if c := w.Run.Crontab; !strings.Contains(c, filepath.Join(dir, "snapback")+" backup") || strings.Contains(c, ">>") || !strings.HasPrefix(c, "MAILTO=me\n") {
		t.Errorf("crontab:\n%s", c)
	}
	kept := filepath.Join(m.Eng.Paths.StateDir, "v1", "snapback")
	holds(t, kept, v1Script)
	if st, err := os.Stat(kept); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", st, err)
	}
}

func TestSwitchFails(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, w *testkit.World, m *Manager, dir string){
		"enable": func(t *testing.T, _ *testkit.World, m *Manager, _ string) {
			lock := filepath.Join(m.Eng.Paths.ConfigDir, ".lock")
			must(t, os.Remove(lock))
			must(t, os.Mkdir(lock, 0o700))
		},
		"keep the script": func(t *testing.T, _ *testkit.World, m *Manager, _ string) {
			putFile(t, filepath.Join(m.Eng.Paths.StateDir, "v1"), "in the way", 0o600)
		},
		"rename": func(t *testing.T, _ *testkit.World, _ *Manager, dir string) { must(t, os.Chmod(dir, 0o500)) },
		"cron": func(_ *testing.T, w *testkit.World, _ *Manager, _ string) {
			w.Run.Refuse = func(text string) bool { return strings.Contains(text, " main") }
		},
		"v1 line": func(_ *testing.T, w *testkit.World, _ *Manager, _ string) {
			w.Run.Refuse = func(text string) bool { return !strings.Contains(text, ">>") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, m, in, dir := besideV1(t)
			breakIt(t, w, m, dir)
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			_, err := m.ActivateV1(context.Background(), in.Found)
			wants(t, err, "v1 stays in charge")
			holds(t, filepath.Join(dir, "snapback"), v1Script)
			if st, err := os.Stat(filepath.Join(dir, "snapback")); err != nil || st.Mode().Perm() != 0o755 {
				t.Errorf("%v, %v", st, err)
			}
			only(t, dir, "snapback", "snapback-v2")
			if w.Run.Crontab != v1Cron {
				t.Errorf("crontab:\n%s", w.Run.Crontab)
			}
			if c, _ := w.Settings(); c.Jobs["main"].Enabled || m.Self != filepath.Join(dir, "snapback-v2") {
				t.Errorf("enabled %v, runs from %s", c.Jobs["main"].Enabled, m.Self)
			}
			holds(t, in.Found.ConfigPath, "")
		})
	}
}
