package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

func (a *app) testCmd() *cobra.Command {
	return &cobra.Command{Use: "test [job]", Short: "Check storage, databases and files", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if len(args) == 0 {
			cfg, _, err := a.settings()
			if err != nil {
				return err
			}
			if args = manage.Sorted(cfg.Jobs); len(args) == 0 {
				return errors.New("there is no job yet; make one with: snapback job add")
			}
		}
		good := true
		for _, job := range args {
			fmt.Fprintln(a.out, job)
			good = a.runChecks(c.Context(), job, true) && good
		}
		if !good {
			return errors.New("some checks failed")
		}
		return nil
	}}
}

func (a *app) doctorCmd() *cobra.Command {
	return &cobra.Command{Use: "doctor", Short: "Find what is wrong with this server's backups, and how to fix it", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		var count [manage.Bad + 1]int
		a.m.Doctor(c.Context(), func(f manage.Finding) {
			count[f.Level]++
			line := [...]string{"✓", "!", "✗"}[f.Level] + " " + f.Name
			if f.Detail != "" {
				line += ": " + f.Detail
			}
			fmt.Fprintln(a.out, runner.Clean(line))
			if f.Fix != "" {
				fmt.Fprintln(a.out, "    Fix:", runner.Clean(f.Fix))
			}
			if f.Level == manage.Bad {
				a.m.Log.Write("doctor: " + line)
			}
		})
		if err := c.Context().Err(); err != nil {
			return err
		}
		if n := count[manage.Bad]; n > 0 {
			return fmt.Errorf("doctor found problems: %d", n)
		}
		if n := count[manage.Warning]; n > 0 {
			fmt.Fprintln(a.out, "No errors. Worth a look:", n)
			return nil
		}
		fmt.Fprintln(a.out, "Everything is in order")
		return nil
	}}
}

func (a *app) scheduleCmd() *cobra.Command {
	return group("schedule", "Manage the cron entries", &cobra.Command{Use: "apply", Short: "Write the cron entries again", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			err := a.m.ApplySchedule(c.Context())
			if err == nil {
				a.say("The schedule is active")
			}
			return err
		}})
}

func (a *app) logsCmd() *cobra.Command {
	var n int
	c := &cobra.Command{Use: "logs", Short: "Show the newest log lines", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		lines, err := a.m.Log.Tail(n)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			lines = []string{"The log is empty."}
		}
		fmt.Fprintln(a.out, strings.Join(lines, "\n"))
		return nil
	}}
	c.Flags().IntVarP(&n, "lines", "n", 50, "how many lines")
	return c
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{Use: "version", Short: "Print the version", Args: cobra.NoArgs, Run: func(*cobra.Command, []string) {
		fmt.Fprintln(a.out, "snapback", engine.Version)
	}}
}

// v1Commands keeps the names scripts for Snapback v1 use.
func (a *app) v1Commands() []*cobra.Command {
	old := func(use, now string, run func(c *cobra.Command, args []string) error) *cobra.Command {
		return &cobra.Command{Use: use, Hidden: true, Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
			fmt.Fprintf(a.errOut, "%s is a v1 command; now it is: %s\n", c.Name(), now)
			return run(c, args)
		}}
	}
	only := func(kind string) func(*cobra.Command, []string) error {
		return func(c *cobra.Command, args []string) error {
			job, err := a.oneJob(args)
			if err != nil {
				return err
			}
			return a.backup(c.Context(), job, engine.BackupOptions{Only: kind})
		}
	}
	return []*cobra.Command{
		old("backup-db", "snapback backup --only db", only("db")),
		old("backup-files", "snapback backup --only files", only("files")),
		old("cleanup", "snapback prune", func(c *cobra.Command, args []string) error {
			job, err := a.oneJob(args)
			if err != nil {
				return err
			}
			return a.pruneAll(c.Context(), job, "", false, true)
		}),
		old("configure", "snapback job add, snapback job edit", func(*cobra.Command, []string) error {
			return usage("see: snapback job add --help")
		}),
		old("cron", "snapback job edit <job> --schedule", func(c *cobra.Command, args []string) error {
			job, err := a.oneJob(nil)
			if err != nil {
				return err
			}
			f := jobFlags{}
			f.add(&cobra.Command{})
			if err := f.cmd.Flags().Set("schedule", append(args, "0 2 * * *")[0]); err != nil {
				return err
			}
			return a.jobSave(c.Context(), job, &f, false)
		}),
	}
}
