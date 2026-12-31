package ui

import (
	"errors"
	"slices"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/testkit"
)

// executed replaces the terminal: it keeps the commands, and calls f for each.
func executed(t *testing.T, f func() error) func() []string {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	old := execute
	execute = func(command string, done func(error) tea.Msg) tea.Cmd {
		return func() tea.Msg {
			mu.Lock()
			calls = append(calls, command)
			mu.Unlock()
			return done(f())
		}
	}
	t.Cleanup(func() { execute = old })
	return func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(calls) }
}

const aptRclone = "sudo apt-get update && sudo apt-get install -y rclone"

func TestInstallOffer(t *testing.T) {
	w := testkit.New(t)
	w.Run.Lack("rclone")
	calls := executed(t, func() error { w.Run.Lack(); return nil })
	u := newUI(t, w).wait("rclone is not installed", aptRclone, "i Install", "c Check again")
	u.press("i").wait("Run this command now?").press("n").wait("rclone is not installed")
	if len(calls()) != 0 {
		t.Errorf("ran %v", calls())
	}
	u.press("i", "y").gone("rclone is not installed").never("i Install")
	if got := calls(); !slices.Equal(got, []string{aptRclone}) {
		t.Errorf("ran %v", got)
	}
}

func TestInstallAll(t *testing.T) {
	w := testkit.New(t)
	w.Run.Lack("rclone", "crontab")
	calls := executed(t, func() error { w.Run.Lack(); return nil })
	newUI(t, w).wait("crontab is not installed").press("i", "y").gone("is not installed")
	if got := calls(); !slices.Equal(got, []string{"(" + aptRclone + ") && (sudo apt-get update && sudo apt-get install -y cron)"}) {
		t.Errorf("ran %v", got)
	}
}

func TestInstallFails(t *testing.T) {
	w := testkit.New(t)
	w.Run.Lack("rclone")
	executed(t, func() error { return errors.New("exit status 100") })
	u := newUI(t, w).wait("rclone is not installed").press("i", "y").wait("exit status 100", "rclone is not installed", "i Install")
	nameServer(u, "web")
	u.wait("New destination")
}

func TestJobFormOffersClient(t *testing.T) {
	u := shopUI(t)
	u.w.Run.Lack("mysqldump", "mariadb-dump")
	tries := 0
	calls := executed(t, func() error {
		if tries++; tries == 1 {
			return errors.New("exit status 100")
		}
		u.w.Run.Lack()
		return nil
	})
	u.press("n").wait("Name").typeText("blog").press("enter").wait("What should be backed up?").press("enter").wait("MariaDB").press("enter")
	u.wait("mysqldump is not installed", "default-mysql-client", "Install it now").press("enter").wait("exit status 100", "Install it now")
	u.press("enter").wait("Host", "localhost").never("not installed")
	if n := len(calls()); n != 2 {
		t.Errorf("ran %d commands", n)
	}
}

func TestJobFormWithoutClient(t *testing.T) {
	u := shopUI(t)
	u.w.Run.Lack("mysqldump", "mariadb-dump")
	u.press("n").wait("Name").typeText("blog").press("enter").wait("What should be backed up?").press("enter").wait("MariaDB").press("enter")
	u.wait("Go on without it").press("down", "enter").wait("still", "not installed").press("down", "enter").wait("Host", "localhost")
}
