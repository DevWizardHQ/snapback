package manage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

// installed puts a program of version 2.0.0 in ~/bin; GitHub has 2.0.1.
func installed(t *testing.T) (*testkit.World, *Manager) {
	t.Helper()
	w, m := newManager(t)
	ready(t, w, m)
	old := engine.Version
	engine.Version = "2.0.0"
	t.Cleanup(func() { engine.Version = old })
	m.Self = filepath.Join(w.Home, "bin", "snapback")
	must(t, os.MkdirAll(filepath.Dir(m.Self), 0o755))
	must(t, os.WriteFile(m.Self, []byte(testkit.Program("2.0.0")), 0o755))
	g := testkit.NewGitHub(t, testkit.Release{Version: "2.0.1", Notes: "better"})
	m.Updates.API, m.Updates.Site = g.URL, g.URL
	return w, m
}

func holds(t *testing.T, file, text string) {
	t.Helper()
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), text) {
		t.Errorf("%s: %q, %v; want %q", file, b, err, text)
	}
}

func isGone(t *testing.T, file string) {
	t.Helper()
	if _, err := os.Lstat(file); err == nil {
		t.Errorf("%s is still there", file)
	}
}

func TestUpdateAndRollback(t *testing.T) {
	_, m := installed(t)
	ctx := context.Background()
	var steps []engine.Step
	m.Eng.Progress = func(s engine.Step) { steps = append(steps, s) }
	r, err := m.FindUpdate(ctx)
	must(t, err)
	must(t, m.Update(ctx, r.Version))
	holds(t, m.Self, "2.0.1")
	if s := steps[len(steps)-1]; s.Phase != "install" || steps[0].Phase != "download" || steps[0].Total == 0 {
		t.Errorf("steps: %+v", steps)
	}
	p, err := m.Previous()
	must(t, err)
	if p == nil || p.Version != "2.0.0" || p.LosesSettings {
		t.Errorf("got %+v", p)
	}
	_, err = m.Rollback(ctx)
	must(t, err)
	holds(t, m.Self, "2.0.0")
}

func TestRollbackBringsScheduleBack(t *testing.T) {
	w, m := installed(t)
	ctx := context.Background()
	must(t, m.ApplySchedule(ctx))
	before := w.Run.Crontab
	must(t, m.Update(ctx, "2.0.1"))
	engine.Version = "2.0.1"
	must(t, os.WriteFile(filepath.Join(w.Paths().Previous(), "info.json"), []byte(`{"version":"2.0.0","settings":0}`), 0o600))
	must(t, m.changeJob("shop", func(j *config.Job) error { j.Enabled = false; return nil }))
	must(t, m.ApplySchedule(ctx))
	if before == "" || w.Run.Crontab == before {
		t.Fatalf("crontab:\n%s", w.Run.Crontab)
	}
	replaced, err := m.Rollback(ctx)
	must(t, err)
	if !replaced || w.Run.Crontab != before {
		t.Errorf("replaced %v, crontab:\n%s", replaced, w.Run.Crontab)
	}
}

func TestUninstallKeepsSettings(t *testing.T) {
	w, m := installed(t)
	must(t, m.Update(context.Background(), "2.0.1"))
	if !strings.Contains(w.Run.Crontab, "backup shop") {
		t.Fatal("no cron entry to remove")
	}
	removed, err := m.Uninstall(context.Background(), false)
	must(t, err)
	if len(removed) == 0 || strings.Contains(w.Run.Crontab, "snapback") {
		t.Errorf("got %v, crontab %q", removed, w.Run.Crontab)
	}
	isGone(t, m.Self)
	isGone(t, w.Paths().Previous())
	if c, s := w.Settings(); len(c.Jobs) != 1 || s.Databases["shop/db"] == "" {
		t.Error("the settings are gone")
	}
}

func TestUninstallDeletesSettings(t *testing.T) {
	w, m := installed(t)
	dir := w.Paths().ConfigDir
	must(t, os.WriteFile(filepath.Join(dir, "config.conf"), []byte("v1"), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "config.toml.2.0.1"), []byte("x"), 0o600))
	_, err := m.Uninstall(context.Background(), true)
	must(t, err)
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "config.conf" {
		t.Errorf("left %v", entries)
	}
}

func TestUninstallFailsWhole(t *testing.T) {
	w, m := installed(t)
	w.Run.Crontab = "# BEGIN SNAPBACK\n"
	if _, err := m.Uninstall(context.Background(), true); err == nil {
		t.Error("no error")
	}
	holds(t, m.Self, "2.0.0")
	w.Settings()

	w.Run.Crontab = ""
	must(t, m.ApplySchedule(context.Background()))
	must(t, os.Chmod(filepath.Dir(m.Self), 0o500))
	_, err := m.Uninstall(context.Background(), true)
	must(t, os.Chmod(filepath.Dir(m.Self), 0o700))
	wants(t, err, "sudo")
	if !strings.Contains(w.Run.Crontab, "backup shop") {
		t.Error("the program is still there, but its schedule is gone")
	}
	w.Settings()
}

func TestUpdateNeedsRights(t *testing.T) {
	_, m := installed(t)
	must(t, os.Chmod(filepath.Dir(m.Self), 0o500))
	err := m.Update(context.Background(), "2.0.1")
	must(t, os.Chmod(filepath.Dir(m.Self), 0o700))
	wants(t, err, "sudo")
	holds(t, m.Self, "2.0.0")
}

func TestRollbackToTheTimeBeforeSettings(t *testing.T) {
	w, m := installed(t)
	ctx := context.Background()
	must(t, m.ApplySchedule(ctx))
	if !strings.Contains(w.Run.Crontab, "shop") {
		t.Fatalf("crontab: %q", w.Run.Crontab)
	}
	must(t, m.Update(ctx, "2.0.1"))
	kept := w.Paths().Previous()
	must(t, errors.Join(os.Remove(filepath.Join(kept, "config.toml")), os.Remove(filepath.Join(kept, "secrets.toml")),
		os.WriteFile(filepath.Join(kept, "info.json"), []byte(`{"version":"2.0.0","settings":0}`), 0o600)))
	_, err := m.Rollback(ctx)
	must(t, err)
	if strings.Contains(w.Run.Crontab, "shop") {
		t.Errorf("crontab: %q", w.Run.Crontab)
	}
}
