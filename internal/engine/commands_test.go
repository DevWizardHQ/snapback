package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

// withCommands has a job whose commands write their name and the result in one file.
func withCommands(t *testing.T, change func(*config.Commands)) (*env, func() string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "log")
	note := func(name string) string { return "echo " + name + ` $SNAPBACK_JOB $SNAPBACK_RESULT >> "` + log + `"` }
	c := config.Commands{Before: note("before"), Success: note("success"), Failure: note("failure"), Always: note("always")}
	if change != nil {
		change(&c)
	}
	x := newEnv(t, func(cfg *config.Config, _ *config.Secrets) { jobOf(cfg, func(j *config.Job) { j.Commands = c }) })
	return x, func() string {
		b, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return strings.Join(strings.Split(strings.TrimSpace(string(b)), "\n"), "; ")
	}
}

func TestCommandsRunAroundABackup(t *testing.T) {
	x, ran := withCommands(t, nil)
	x.backupAt(day(1))
	if got := ran(); got != "before shop; success shop complete; always shop complete" {
		t.Errorf("got %s", got)
	}
	x.db.fail["dump blog"] = errors.New("broken")
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); !errors.Is(err, ErrPartial) {
		t.Fatal(err)
	}
	if got := ran(); got != "before shop; failure shop partial; always shop partial" {
		t.Errorf("got %s", got)
	}
	x.store.fail["check"] = errors.New("no bucket")
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); err == nil {
		t.Fatal("no error")
	}
	if got := ran(); got != "before shop; failure shop failed; always shop failed" {
		t.Errorf("got %s", got)
	}
}

func TestFailingCommandBeforeStopsTheBackup(t *testing.T) {
	x, ran := withCommands(t, func(c *config.Commands) { c.Before = "echo the queue is busy; exit 3" })
	var said string
	x.Output = func(what, text string) { said += what + ": " + text }
	_, err := x.Backup(ctx, "shop", BackupOptions{})
	if err == nil || !strings.Contains(err.Error(), "command before the backup") || !strings.Contains(err.Error(), "code 3") || strings.Contains(err.Error(), "queue") {
		t.Errorf("got %v", err)
	}
	if got := ran(); got != "failure shop failed; always shop failed" || len(x.store.objects) != 0 || x.lastRun().Result != "failed" {
		t.Errorf("got %s, %v", got, x.store.names())
	}
	if !strings.Contains(said, "the queue is busy") {
		t.Errorf("the output went nowhere: %q", said)
	}
	if x.sentStatus("failed") == "" {
		t.Errorf("sent %v", x.sent)
	}
}

func TestFailingCommandAfterKeepsTheBackup(t *testing.T) {
	x, ran := withCommands(t, func(c *config.Commands) { c.Success = "exit 1" })
	x.backupAt(day(1))
	if got := ran(); got != "before shop; always shop complete" || x.lastRun().Result != "complete" {
		t.Errorf("got %s, %+v", got, x.lastRun())
	}
	if !strings.Contains(x.sentStatus("warning"), "after a good backup") {
		t.Errorf("sent %v", x.sent)
	}
}

func TestCancelledBackupStillCleansUp(t *testing.T) {
	x, ran := withCommands(t, nil)
	c, cancel := context.WithCancel(ctx)
	x.db.beforeRun = func(op, _ string) {
		if op == "dump" {
			cancel()
		}
	}
	if _, err := x.Backup(c, "shop", BackupOptions{}); err == nil {
		t.Fatal("no error")
	}
	if got := ran(); got != "before shop; failure shop failed; always shop failed" {
		t.Errorf("got %s", got)
	}
}

func TestSlowCommandIsStopped(t *testing.T) {
	old := commandMinute
	commandMinute = 200 * time.Millisecond
	t.Cleanup(func() { commandMinute = old })
	x, ran := withCommands(t, func(c *config.Commands) { c.Before, c.Minutes = "sleep 30", 1 })
	begun := time.Now()
	if _, err := x.Backup(ctx, "shop", BackupOptions{}); err == nil || !strings.Contains(err.Error(), "longer than 1 minute") {
		t.Errorf("got %v", err)
	}
	if time.Since(begun) > 10*time.Second || !strings.Contains(ran(), "always") {
		t.Error("it was not stopped")
	}
}

func TestCommandMayLeaveAProgramBehind(t *testing.T) {
	x, _ := withCommands(t, func(c *config.Commands) { c.Before = "sleep 8 & echo started" })
	begun := time.Now()
	x.backupAt(day(1))
	if time.Since(begun) > 6*time.Second {
		t.Error("the backup waited for a program in the background")
	}
}

func TestCommandOutputHidesSecrets(t *testing.T) {
	x, _ := withCommands(t, func(c *config.Commands) {
		c.Before = "echo " + dbPassword + " >&2; head -c 100000 /dev/zero | tr '\\0' x; echo end"
	})
	var said string
	x.Output = func(_, text string) { said = text }
	x.backupAt(day(1))
	if strings.Contains(said, dbPassword) || !strings.HasSuffix(strings.TrimSpace(said), "end") || len(said) > commandOutput+100 {
		t.Errorf("got %d bytes", len(said))
	}
}
