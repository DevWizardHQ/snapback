package manage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
		"a failed backup":    {func(t *testing.T, w *testkit.World, _ *Manager) { ran(t, w, "failed", noon.Add(-time.Hour)) }, Bad, "job shop", "failed", "snapback logs"},
		"a disabled job":     {func(t *testing.T, _ *testkit.World, m *Manager) { must(t, m.DisableJob(context.Background(), "shop")) }, Warning, "job shop", "disabled", "snapback job enable shop"},
		"storage that fails": {func(_ *testing.T, w *testkit.World, _ *Manager) { w.BreakStorage(errors.New("access denied")) }, Bad, "destination main", "access denied", ""},
		"a full disk":        {func(t *testing.T, w *testkit.World, _ *Manager) { diskSpace(t, 100<<20) }, Bad, "disk", "100.0 MB", ""},
		"no job": {func(t *testing.T, _ *testkit.World, m *Manager) {
			must(t, m.RemoveJob(context.Background(), "shop"))
		}, Warning, "jobs", "no job", "snapback job add"},
	} {
		t.Run(name, func(t *testing.T) {
			w, m := healthy(t)
			c.do(t, w, m)
			finds(t, doctor(m), c.level, c.what, c.detail, c.fix)
		})
	}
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
