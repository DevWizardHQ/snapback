package manage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

var noon = time.Date(2026, 7, 15, 12, 0, 0, 0, time.Local)

func overview(t *testing.T, m *Manager) Status {
	t.Helper()
	all, err := m.Overview(noon)
	must(t, err)
	if len(all) != 1 || all[0].Name != "shop" {
		t.Fatalf("got %+v", all)
	}
	return all[0]
}

func enabledAt(t *testing.T, at time.Time) (*testkit.World, *Manager) {
	w, m := newManager(t)
	m.Eng.Now = func() time.Time { return at }
	ready(t, w, m)
	return w, m
}

func ran(t *testing.T, w *testkit.World, result string, at time.Time) {
	t.Helper()
	must(t, state.Record(w.Paths(), state.Run{Job: "shop", Result: result, Started: at, Finished: at}))
}

func TestOverdueWhenCronNeverRan(t *testing.T) {
	w, m := enabledAt(t, noon.AddDate(0, 0, -3))
	if s := overview(t, m); !s.Overdue || s.Last != nil || s.Good != nil || !s.Next.Equal(time.Date(2026, 7, 16, 2, 0, 0, 0, time.Local)) {
		t.Errorf("got %+v", s)
	}
	ran(t, w, "failed", noon.Add(-10*time.Hour))
	if s := overview(t, m); !s.Overdue || s.Last.Result != "failed" {
		t.Errorf("got %+v", s)
	}
}

func TestNotOverdueJustAfterEnabling(t *testing.T) {
	w, m := enabledAt(t, noon.AddDate(0, 0, -60))
	ran(t, w, "complete", noon.AddDate(0, 0, -30))
	ctx := context.Background()
	must(t, m.DisableJob(ctx, "shop"))
	m.Eng.Now = func() time.Time { return noon.Add(-time.Hour) }
	must(t, m.EnableJob(ctx, "shop", ""))
	if s := overview(t, m); s.Overdue {
		t.Errorf("got %+v", s)
	}
}

func TestOldJobWithoutSince(t *testing.T) {
	w, m := enabledAt(t, noon)
	must(t, m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error {
		j := c.Jobs["shop"]
		j.Since = time.Time{}
		c.Jobs["shop"] = j
		return nil
	}))
	if s := overview(t, m); s.Overdue {
		t.Error("overdue, although nothing is known")
	}
	ran(t, w, "failed", noon.AddDate(0, 0, -5))
	if s := overview(t, m); !s.Overdue {
		t.Error("only failed runs for five days, but not overdue")
	}
}

func TestDisabledIsNeverOverdue(t *testing.T) {
	_, m := enabledAt(t, noon.AddDate(0, 0, -3))
	must(t, m.DisableJob(context.Background(), "shop"))
	if s := overview(t, m); s.Overdue || !s.Next.IsZero() {
		t.Errorf("got %+v", s)
	}
}

func TestPartialIsNotGood(t *testing.T) {
	w, m := enabledAt(t, noon.AddDate(0, 0, -9))
	ran(t, w, "complete", noon.AddDate(0, 0, -2))
	ran(t, w, "partial", noon.AddDate(0, 0, -1))
	if s := overview(t, m); s.Last.Result != "partial" || s.Good == nil || !s.Good.Started.Equal(noon.AddDate(0, 0, -2)) || !s.Overdue {
		t.Errorf("got %+v", s)
	}
}

func TestOverviewWorksWithoutStorage(t *testing.T) {
	w, m := enabledAt(t, noon)
	w.BreakStorage(errors.New("offline"))
	overview(t, m)
}

func TestPlainEditKeepsSince(t *testing.T) {
	w, m := enabledAt(t, noon.AddDate(0, 0, -3))
	m.Eng.Now = func() time.Time { return noon }
	c, _ := w.Settings()
	j, before := c.Jobs["shop"], c.Jobs["shop"].Since
	j.Retention.Daily, j.Since = 30, time.Time{}
	must(t, m.SaveJob(context.Background(), "shop", JobChange{Job: j}, false))
	if c, _ := w.Settings(); !c.Jobs["shop"].Since.Equal(before) {
		t.Errorf("got %v, want %v", c.Jobs["shop"].Since, before)
	}
	j.Schedule = "0 5 * * *"
	must(t, m.SaveJob(context.Background(), "shop", JobChange{Job: j}, false))
	if c, _ := w.Settings(); !c.Jobs["shop"].Since.Equal(noon) {
		t.Errorf("got %v", c.Jobs["shop"].Since)
	}
}

func TestImportedJobIsNotOverdue(t *testing.T) {
	w, m := enabledAt(t, noon.AddDate(0, 0, -60))
	file := filepath.Join(w.Home, "settings.toml")
	must(t, m.Export(file, ""))
	b, err := m.ReadExport(file, "")
	must(t, err)
	m.Eng.Now = func() time.Time { return noon }
	must(t, m.Load(context.Background(), b))
	if s := overview(t, m); s.Overdue {
		t.Errorf("got %+v", s)
	}
}
