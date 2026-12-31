package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

func ran(t *testing.T, w *testkit.World, job, result string, ago time.Duration, change ...func(*state.Run)) {
	t.Helper()
	at := time.Now().Add(-ago)
	r := state.Run{Job: job, Result: result, Started: at, Finished: at, Size: 5 << 20}
	for _, f := range change {
		f(&r)
	}
	must(t, state.Record(w.Paths(), r))
}

func setJob(t *testing.T, m *manage.Manager, name string, f func(*config.Job)) {
	t.Helper()
	must(t, m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error {
		j := c.Jobs[name]
		f(&j)
		c.Jobs[name] = j
		return nil
	}))
}

func TestDashboardShowsEveryState(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	for _, name := range []string{"broken", "half", "late", "off", "unproven", "keyless", "fresh"} {
		addJob(t, w, m, name, nil)
	}
	ran(t, w, "shop", "complete", time.Minute)
	ran(t, w, "broken", "failed", time.Minute, func(r *state.Run) { r.Error = "could not connect to the database server" })
	ran(t, w, "half", "partial", time.Minute, func(r *state.Run) {
		r.Missing = []manifest.Failure{{Source: "db", Name: "blog", Reason: "broken table"}}
	})
	setJob(t, m, "late", func(j *config.Job) { j.Since = time.Now().AddDate(0, 0, -3) })
	must(t, m.DisableJob(context.Background(), "off"))
	setJob(t, m, "unproven", func(j *config.Job) { j.Enabled, j.Encryption.Saved = false, false })
	setJob(t, m, "keyless", func(j *config.Job) {
		j.Enabled = false
		j.Encryption = config.Encryption{Mode: "key", Recipient: "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"}
	})
	u := newUI(t, w)
	u.wait("8 jobs, 5 enabled, 3 need attention")
	for job, want := range map[string]string{"shop": "✓ ", "broken": "✗ failed", "half": "! partial", "late": "! overdue", "off": "– disabled",
		"unproven": "– password not confirmed", "keyless": "– key not confirmed", "fresh": "never"} {
		if l := u.line(" " + job + " "); !strings.Contains(l, want) {
			t.Errorf("%s: got %q, want %q", job, l, want)
		}
	}
	u.wait("could not connect to the database server")
	u.press("down", "down").wait("db/blog", "broken table")
}

func TestDashboardOpensWithoutStorage(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	addJob(t, w, m, "blog", nil)
	release := make(chan struct{})
	w.Store.Hook(func(ctx context.Context, _ string) error {
		select {
		case <-release:
			return errors.New("the bucket cannot be reached")
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	u := newUI(t, w)
	u.wait("blog", "shop", "…")
	u.press("down")
	if !strings.Contains(u.line("shop"), "▸") {
		t.Errorf("keys do not work:\n%s", u.screen())
	}
	close(release)
	u.wait("?", "the bucket cannot be reached")
}

func TestDashboardSeesCronRuns(t *testing.T) {
	old := refresh
	refresh = 30 * time.Millisecond
	t.Cleanup(func() { refresh = old })
	w := testkit.New(t)
	setUp(t, w)
	u := newUI(t, w)
	u.wait("never")
	ran(t, w, "shop", "failed", time.Minute)
	u.wait("✗ failed")
}

func TestDashboardWithoutJobs(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	must(t, m.RemoveJob(context.Background(), "shop"))
	u := newUI(t, w).wait("New job").press("esc")
	u.wait("No jobs yet", "n New job").press("b", "r", "p", "enter").wait("No jobs yet")
}

func TestDashboardManyJobs(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	must(t, m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		for i := range 60 {
			c.Jobs[fmt.Sprintf("job-%02d", i)] = c.Jobs["shop"]
		}
		return nil
	}))
	u := newUI(t, w)
	for i := range 60 {
		if l := u.line("▸"); !strings.Contains(l, fmt.Sprintf("job-%02d", i)) {
			t.Fatalf("job %d is not on the screen:\n%s", i, u.screen())
		}
		u.press("down")
	}
}

func TestIdentityWarning(t *testing.T) {
	w := testkit.New(t)
	m := setUp(t, w)
	if c, _ := w.Settings(); c.Server.MachineID == "" {
		t.Skip("this machine has no ID")
	}
	newUI(t, w).wait("shop").never("Nothing is pruned")
	must(t, m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error { c.Server.MachineID = "other"; return nil }))
	newUI(t, w).wait("Nothing is pruned", "i Server")
}

func TestWhen(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 30, 0, 0, time.Local)
	for ago, want := range map[time.Duration]string{0: "today 00:30", time.Hour: "yesterday 23:30", -24 * time.Hour: "tomorrow 00:30",
		72 * time.Hour: "3 days ago", 30 * 24 * time.Hour: "2025-12-02 00:30", -72 * time.Hour: "2026-01-04 00:30"} {
		if got := when(now.Add(-ago), now); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestActionDoesNotWaitForStorage(t *testing.T) {
	w := testkit.New(t)
	must(t, setUp(t, w).DisableJob(context.Background(), "shop"))
	w.Store.Hook(func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() })
	u := newUI(t, w).wait("shop")
	u.press("e").wait("Enable job").press("y")
	u.until("the job was not enabled", func(string) bool { return u.job("shop").Enabled })
}
