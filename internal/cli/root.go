// Package cli is the snapback command line.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/ui"
)

const (
	exitOK = iota
	exitFailed
	exitUsage
	exitPartial
)

var (
	newEngine    = engine.New
	newManager   = manage.New
	openUI       = ui.Run
	startAgain   = func(program string) error { return syscall.Exec(program, os.Args, os.Environ()) }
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
	m           *manage.Manager
	tty         bool
	quiet       bool
	started     bool
	lastStep    string
}

func Run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	// cron starts with a short PATH that often lacks rclone and the database tools. Homebrew links neither client.
	_ = os.Setenv("PATH", strings.TrimPrefix(os.Getenv("PATH")+":/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/opt/homebrew/bin"+
		":/opt/homebrew/opt/mysql-client/bin:/opt/homebrew/opt/libpq/bin:/usr/local/opt/mysql-client/bin:/usr/local/opt/libpq/bin", ":"))
	home, _ := os.UserHomeDir()
	p := paths.Resolve(os.Geteuid(), home)
	eng, err := newEngine(p)
	if err != nil {
		fmt.Fprintln(errOut, "Error:", err)
		return exitFailed
	}
	m, err := newManager(eng)
	if err != nil {
		fmt.Fprintln(errOut, "Error:", err)
		return exitFailed
	}
	a := &app{eng: eng, m: m, in: in, lines: bufio.NewReader(in), out: out, errOut: errOut, tty: isTerminal(in)}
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
		a.m.Log.Write("error: " + text)
	}
	var u *usageError
	switch {
	case !a.started, errors.As(err, &u):
		return exitUsage
	case incomplete(err):
		return exitPartial
	}
	return exitFailed
}

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use: "snapback", Short: "Back up databases and files, encrypted, to S3-compatible storage",
		SilenceErrors: true, SilenceUsage: true, Args: cobra.NoArgs,
		PersistentPreRun: func(*cobra.Command, []string) { a.started = true },
		RunE: func(c *cobra.Command, _ []string) error {
			if !a.tty || !isTerminal(a.out) || os.Getenv("TERM") == "dumb" {
				return c.Help()
			}
			if _, _, err := a.settings(); err != nil && !errors.Is(err, config.ErrNoConfig) {
				return err
			}
			err := openUI(c.Context(), a.m, a.in, a.out)
			if errors.Is(err, ui.ErrRestart) {
				return startAgain(a.m.Self)
			}
			return err
		},
	}
	root.CompletionOptions.HiddenDefaultCmd = true
	root.AddCommand(a.backupCmd(), a.listCmd(), a.downloadCmd(), a.verifyCmd(), a.pinCmd(true), a.pinCmd(false), a.pruneCmd(), a.restoreCmd(), a.restoreTestCmd(),
		a.jobCmd(), a.destinationCmd(), a.notifyCmd(), a.testCmd(), a.doctorCmd(), a.serverCmd(), a.configCmd(), a.importV1Cmd(), a.scheduleCmd(), a.logsCmd(), a.versionCmd(),
		a.updateCmd(), a.rollbackCmd(), a.uninstallCmd(), a.selfCheckCmd(), a.selfInstallCmd(), a.missingToolsCmd())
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
	a.m.Log.Write(line)
}

func (a *app) warn(format string, args ...any) {
	line := "Warning: " + a.eng.Redactor.String(fmt.Sprintf(format, args...))
	if !a.quiet {
		fmt.Fprintln(a.errOut, line)
	}
	a.m.Log.Write(line)
}

func (a *app) settings() (config.Config, config.Secrets, error) {
	c, s, warnings, err := a.m.Settings()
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
	names := manage.Sorted(c.Jobs)
	if len(names) == 1 {
		return names[0], nil
	}
	if len(names) == 0 {
		return "", errors.New("there is no job yet; make one with: snapback job add")
	}
	return "", usage("name a job: %s", strings.Join(names, ", "))
}
