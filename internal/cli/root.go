// Package cli is the snapback command line.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/schedule"
)

const (
	exitOK = iota
	exitFailed
	exitUsage
	exitPartial
)

var (
	newEngine    = engine.New
	errCancelled = errors.New("cancelled, nothing was changed")
	errReported  = errors.New("")
)

type usageError struct{ text string }

func (u *usageError) Error() string { return u.text }

func usage(format string, a ...any) error { return &usageError{fmt.Sprintf(format, a...)} }

type app struct {
	eng         *engine.Engine
	in          io.Reader
	lines       *bufio.Reader
	out, errOut io.Writer
	log         logFile
	tty         bool
	quiet       bool
	started     bool
	lastStep    string
}

func Run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	// cron starts with a short PATH that often lacks rclone and the database tools.
	_ = os.Setenv("PATH", strings.TrimPrefix(os.Getenv("PATH")+":/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/opt/homebrew/bin", ":"))
	home, _ := os.UserHomeDir()
	p := paths.Resolve(os.Geteuid(), home)
	eng, err := newEngine(p)
	if err != nil {
		fmt.Fprintln(errOut, "Error:", err)
		return exitFailed
	}
	a := &app{eng: eng, in: in, lines: bufio.NewReader(in), out: out, errOut: errOut, tty: isTerminal(in),
		log: logFile{path: filepath.Join(p.LogDir, "snapback.log"), limit: 10 << 20}}
	eng.Progress = a.step
	root := a.root()
	root.SetArgs(args)
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(errOut)
	err = root.ExecuteContext(ctx)
	if err == nil {
		return exitOK
	}
	text := eng.Redactor.String(err.Error())
	if text != "" {
		fmt.Fprintln(errOut, "Error:", text)
		a.log.write("error: " + text)
	}
	var u *usageError
	switch {
	case !a.started, errors.As(err, &u):
		return exitUsage
	case errors.Is(err, engine.ErrPartial):
		return exitPartial
	}
	return exitFailed
}

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use: "snapback", Short: "Back up databases and files, encrypted, to S3-compatible storage",
		SilenceErrors: true, SilenceUsage: true, Args: cobra.NoArgs,
		PersistentPreRun: func(*cobra.Command, []string) { a.started = true },
		RunE:             func(c *cobra.Command, _ []string) error { return c.Help() },
	}
	root.CompletionOptions.HiddenDefaultCmd = true
	root.AddCommand(a.backupCmd(), a.listCmd(), a.downloadCmd(), a.verifyCmd(), a.pinCmd(true), a.pinCmd(false), a.pruneCmd(), a.restoreCmd(),
		a.jobCmd(), a.destinationCmd(), a.notifyCmd(), a.testCmd(), a.serverCmd(), a.configCmd(), a.importV1Cmd(), a.scheduleCmd(), a.logsCmd(), a.versionCmd())
	root.AddCommand(a.v1Commands()...)
	return root
}

func (a *app) step(s engine.Step) {
	line := strings.TrimSpace(s.Phase + ": " + s.Item)
	if line == a.lastStep {
		return
	}
	a.lastStep = line
	if s.Phase == "warning" {
		a.warn("%s", s.Item)
	} else if a.tty && !a.quiet {
		fmt.Fprintln(a.errOut, "·", strings.TrimSuffix(line, ":"))
	}
}

// say prints a result and logs it.
func (a *app) say(format string, args ...any) {
	line := a.eng.Redactor.String(fmt.Sprintf(format, args...))
	if !a.quiet {
		fmt.Fprintln(a.out, line)
	}
	a.log.write(line)
}

func (a *app) warn(format string, args ...any) {
	line := "Warning: " + a.eng.Redactor.String(fmt.Sprintf(format, args...))
	if !a.quiet {
		fmt.Fprintln(a.errOut, line)
	}
	a.log.write(line)
}

func (a *app) settings() (config.Config, config.Secrets, error) {
	c, s, warnings, err := a.eng.Store.Load()
	a.eng.Redactor.Add(s.All()...)
	for _, w := range warnings {
		a.warn("%s", w)
	}
	return c, s, err
}

// oneJob returns the named job, or the only one.
func (a *app) oneJob(args []string) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}
	c, _, err := a.settings()
	if err != nil {
		return "", err
	}
	names := sorted(c.Jobs)
	if len(names) == 1 {
		return names[0], nil
	}
	if len(names) == 0 {
		return "", errors.New("there is no job yet; make one with: snapback job add")
	}
	return "", usage("name a job: %s", strings.Join(names, ", "))
}

func (a *app) applySchedule(ctx context.Context) error {
	c, _, err := a.settings()
	if err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	if err := schedule.Install(ctx, a.eng.Paths, c.Jobs, binary, a.eng.Runner); err != nil {
		return fmt.Errorf("the settings are saved, but the schedule is not active: %w", err)
	}
	return nil
}

type logFile struct {
	path  string
	limit int64
}

const oldLogs = 5

// write never fails a command, and never creates the settings folder by itself.
func (l logFile) write(line string) {
	if st, err := os.Stat(l.path); err == nil && st.Size() >= l.limit {
		for i := oldLogs - 1; i > 0; i-- {
			_ = os.Rename(fmt.Sprintf("%s.%d", l.path, i), fmt.Sprintf("%s.%d", l.path, i+1))
		}
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), strings.ReplaceAll(line, "\n", "\n    "))
}
