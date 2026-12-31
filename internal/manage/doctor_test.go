package manage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func doctor(m *Manager) (out []Finding) {
	m.Doctor(context.Background(), func(f Finding) { out = append(out, f) })
	return out
}

func healthy(t *testing.T) (*testkit.World, *Manager) {
	t.Helper()
	w, m := enabledAt(t, noon)
	must(t, m.ApplySchedule(context.Background()))
	ran(t, w, "complete", noon.Add(-10*time.Hour))
	return w, m
}

func finds(t *testing.T, all []Finding, l Level, name, detail, fix string) {
	t.Helper()
	for _, f := range all {
		if f.Level == l && strings.Contains(f.Name, name) && strings.Contains(f.Detail, detail) && strings.Contains(f.Fix, fix) {
			return
		}
	}
	t.Errorf("no finding %d %q %q %q in %+v", l, name, detail, fix, all)
}

func TestDoctorFindsNothing(t *testing.T) {
	_, m := healthy(t)
	all := doctor(m)
	for _, f := range all {
		if f.Level != Fine {
			t.Errorf("got %+v", f)
		}
	}
	for _, name := range []string{"settings", "programs", "schedule", "job shop", "shop: destination main", "shop: database server", "disk"} {
		finds(t, all, Fine, name, "", "")
	}
}

func TestDoctorFinds(t *testing.T) {
	for name, c := range map[string]struct {
		do          func(t *testing.T, w *testkit.World, m *Manager)
		level       Level
		what        string
		detail, fix string
	}{
		"a missing program": {func(_ *testing.T, w *testkit.World, _ *Manager) { w.Run.Lack("rclone") }, Bad, "rclone", "not installed", "rclone"},
		"a lost schedule":   {func(_ *testing.T, w *testkit.World, _ *Manager) { w.Run.Crontab = "" }, Bad, "schedule", "differs", "snapback schedule apply"},
		"an old schedule": {func(t *testing.T, w *testkit.World, _ *Manager) {
			w.Run.Crontab = strings.Replace(w.Run.Crontab, "0 2 ", "0 5 ", 1)
		}, Bad, "schedule", "differs", "snapback schedule apply"},
		"no cron service": {func(_ *testing.T, _ *testkit.World, m *Manager) {
			m.Eng.Now = func() time.Time { return noon.AddDate(0, 0, 3) }
		}, Bad, "job shop", "cron service", "snapback backup shop"},
		"a failed backup": {func(t *testing.T, w *testkit.World, _ *Manager) { ran(t, w, "failed", noon.Add(-time.Hour)) }, Bad, "job shop", "failed", "snapback logs"},
		"a failed copy": {func(t *testing.T, w *testkit.World, _ *Manager) {
			must(t, state.Record(w.Paths(), state.Run{Job: "shop", Result: "complete", Started: noon.Add(-time.Hour), FailedCopies: map[string]string{"offsite": "no bucket"}}))
		}, Bad, "job shop", "offsite: no bucket", "snapback backup shop"},
		"a disabled job":     {func(t *testing.T, _ *testkit.World, m *Manager) { must(t, m.DisableJob(context.Background(), "shop")) }, Warning, "job shop", "disabled", "snapback job enable shop"},
		"storage that fails": {func(_ *testing.T, w *testkit.World, _ *Manager) { w.BreakStorage(errors.New("access denied")) }, Bad, "destination main", "access denied", ""},
		"a full disk":        {func(t *testing.T, w *testkit.World, _ *Manager) { diskSpace(t, 100<<20) }, Warning, "disk", "100.0 MB", ""},
		"no job": {func(t *testing.T, _ *testkit.World, m *Manager) {
			must(t, m.RemoveJob(context.Background(), "shop"))
		}, Warning, "jobs", "no job", "snapback job add --help"},
		"a stopped cron behind an old failure": {func(t *testing.T, w *testkit.World, m *Manager) {
			ran(t, w, "failed", noon.Add(-time.Hour))
			m.Eng.Now = func() time.Time { return noon.AddDate(0, 0, 21) }
		}, Bad, "job shop", "cron service", "snapback backup shop"},
		"a long run": {func(t *testing.T, w *testkit.World, m *Manager) {
			m.Eng.Now = func() time.Time { return noon.AddDate(0, 0, 3) }
			unlock, err := state.Lock(context.Background(), w.Paths(), nil)
			must(t, err)
			t.Cleanup(unlock)
		}, Fine, "job shop", "running now", ""},
		"a full work folder": {func(t *testing.T, w *testkit.World, m *Manager) {
			work := t.TempDir()
			must(t, m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error {
				c.WorkDir = filepath.Join(work, "deep", "er")
				return nil
			}))
			old := freeBytes
			freeBytes = func(p string) (int64, error) {
				if p == work {
					return 1 << 20, nil
				}
				return 1 << 40, nil
			}
			t.Cleanup(func() { freeBytes = old })
		}, Warning, "disk", "1.0 MB", ""},
	} {
		t.Run(name, func(t *testing.T) {
			w, m := healthy(t)
			c.do(t, w, m)
			finds(t, doctor(m), c.level, c.what, c.detail, c.fix)
		})
	}
}

func TestDoctorLeavesDisabledJobsAlone(t *testing.T) {
	w, m := healthy(t)
	must(t, m.DisableJob(context.Background(), "shop"))
	w.DB.Fail["ping"] = errors.New("no server")
	w.BreakStorage(errors.New("no storage"))
	w.Run.Lack("mysql", "mariadb")
	for _, f := range doctor(m) {
		if f.Level == Bad {
			t.Errorf("got %+v", f)
		}
	}
}

func TestDoctorAcceptsChosenParts(t *testing.T) {
	w, m := healthy(t)
	must(t, state.Record(w.Paths(), state.Run{Job: "shop", Result: "partial", Started: noon.Add(-time.Hour),
		Missing: []manifest.Failure{{Source: "files", Name: "all", Reason: engine.NotSelected}}}))
	finds(t, doctor(m), Fine, "job shop", "complete", "")
}

func diskSpace(t *testing.T, n int64) {
	old := freeBytes
	freeBytes = func(string) (int64, error) { return n, nil }
	t.Cleanup(func() { freeBytes = old })
}

func TestDoctorLooksForUpdate(t *testing.T) {
	_, m := installed(t)
	finds(t, doctor(m), Warning, "version", "2.0.1", "snapback update")
	m.Updates.API = "http://127.0.0.1:1"
	finds(t, doctor(m), Warning, "version", "", "")
}

func TestDoctorBeforeSetup(t *testing.T) {
	w, m := newManager(t)
	w.Run.Lack("rclone")
	all := doctor(m)
	finds(t, all, Bad, "settings", "not set up", "")
	finds(t, all, Bad, "rclone", "not installed", "rclone")
}

func TestDoctorShowsNoSecret(t *testing.T) {
	w, m := healthy(t)
	w.BreakStorage(errors.New("bad key " + keys.SecretAccessKey))
	for _, f := range doctor(m) {
		if strings.Contains(f.Detail+f.Fix, keys.SecretAccessKey) {
			t.Errorf("got %+v", f)
		}
	}
}

func TestDoctorChangesNoSettings(t *testing.T) {
	w, m := healthy(t)
	before, _ := w.Settings()
	cron := w.Run.Crontab
	w.Run.Crontab = "0 1 * * * mine\n"
	doctor(m)
	if after, _ := w.Settings(); len(after.Jobs) != len(before.Jobs) || w.Run.Crontab == cron {
		t.Error("doctor changed something")
	}
}

func TestDoctorReadsRestoreTests(t *testing.T) {
	_, m := healthy(t)
	at := noon.Add(-10 * time.Hour)
	must(t, m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error {
		j := c.Jobs["shop"]
		j.Test.Schedule, j.Since = "0 5 * * *", at
		c.Jobs["shop"] = j
		return nil
	}))
	record := func(result, text string) {
		must(t, state.RecordTest(m.Eng.Paths, "shop", state.Test{ID: "x", Result: result, Error: text, Started: at}))
	}
	record(state.TestGood, "")
	finds(t, doctor(m), Fine, "job shop", "restore test", "")
	finds(t, doctor(m), Warning, "job shop", "did not run when it should have", "restore-test shop")
	at = noon.Add(-time.Hour)
	record(state.TestSkipped, "no room")
	finds(t, doctor(m), Warning, "job shop", "skipped: no room", "restore-test shop")
	record(state.TestFailed, "bad row")
	finds(t, doctor(m), Bad, "job shop", "failed: bad row", "restore-test shop")
}
