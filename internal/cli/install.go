package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

// selfCheckCmd is what an installed version asks of a new one before it is replaced.
func (a *app) selfCheckCmd() *cobra.Command {
	return &cobra.Command{Use: "self-check", Hidden: true, Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		if _, _, err := a.settings(); err != nil && !errors.Is(err, config.ErrNoConfig) && !errors.Is(err, config.ErrNeedRoot) {
			return err
		}
		fmt.Fprintln(a.out, "ok", engine.Version, config.CurrentVersion)
		return nil
	}}
}

// selfInstallCmd is what the install script starts after it checked the download.
func (a *app) selfInstallCmd() *cobra.Command {
	return &cobra.Command{Use: "self-install <folder>", Hidden: true, Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		dir, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}
		a.eng.Progress = func(s engine.Step) {
			if s.Item == engine.Waiting {
				fmt.Fprintln(a.errOut, "·", engine.Waiting)
			}
		}
		placed, err := a.m.SelfInstall(c.Context(), dir)
		if err == nil {
			fmt.Fprintln(a.out, placed)
		}
		return err
	}}
}

// missingToolsCmd tells the install script what else the server needs.
func (a *app) missingToolsCmd() *cobra.Command {
	return &cobra.Command{Use: "missing-tools [database type]...", Hidden: true, RunE: func(c *cobra.Command, kinds []string) error {
		for _, t := range a.m.MissingTools(c.Context(), kinds...) {
			text := t.Problem
			if t.Command != "" {
				text += ". Install it with: " + t.Command
			}
			fmt.Fprintln(a.out, runner.Clean(text))
		}
		return nil
	}}
}

// typed is the command as this person has to type it.
func (a *app) typed(command string) string {
	if a.eng.Paths.Root && os.Getenv("SUDO_USER") != "" {
		return "sudo " + a.m.Command() + " " + command
	}
	return a.m.Command() + " " + command
}

func (a *app) updateCmd() *cobra.Command {
	var check, yes bool
	c := &cobra.Command{Use: "update", Aliases: []string{"upgrade"}, Short: "Install a newer version of Snapback", Args: cobra.NoArgs}
	c.Flags().BoolVar(&check, "check", false, "only show what is new")
	c.Flags().BoolVar(&yes, "yes", false, "do not ask")
	c.RunE = func(c *cobra.Command, _ []string) error {
		r, err := a.m.FindUpdate(c.Context())
		if err != nil {
			return err
		}
		if r == nil {
			fmt.Fprintf(a.out, "Snapback %s is the newest version\n", engine.Version)
			return nil
		}
		fmt.Fprintf(a.out, "Installed: %s\nNew:       %s, published %s\n\n%s\n\n", engine.Version, r.Version, r.Published.Format(time.DateOnly), runner.CleanLines(r.Notes))
		if check {
			return nil
		}
		if err := a.confirm(c.Context(), yes, "Install version "+r.Version+"?"); err != nil {
			return err
		}
		if err := a.m.Update(c.Context(), r.Version); err != nil {
			return err
		}
		a.say("Snapback %s is installed. To go back to %s: %s", r.Version, engine.Version, a.typed("rollback"))
		return nil
	}
	return c
}

func (a *app) rollbackCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{Use: "rollback", Short: "Go back to the version from before the last update", Args: cobra.NoArgs}
	c.Flags().BoolVar(&yes, "yes", false, "do not ask")
	c.RunE = func(c *cobra.Command, _ []string) error {
		p, err := a.m.Previous()
		if err != nil {
			return err
		}
		if p == nil {
			if _, _, err := a.settings(); errors.Is(err, config.ErrNeedRoot) {
				return err
			}
			return errors.New("no earlier version is kept, so there is nothing to go back to")
		}
		if err := a.confirm(c.Context(), yes, p.Text()+" Go back?"); err != nil {
			return err
		}
		replaced, err := a.m.Rollback(c.Context())
		if err != nil {
			return err
		}
		a.say("Snapback %s is installed", p.Version)
		if replaced {
			a.say("The settings of version %s are kept in %s.%s", engine.Version, a.eng.Paths.Config(), engine.Version)
		}
		return nil
	}
	return c
}

func (a *app) uninstallCmd() *cobra.Command {
	var settings, yes bool
	c := &cobra.Command{Use: "uninstall", Short: "Remove Snapback from this server; backups in storage stay", Args: cobra.NoArgs}
	c.Flags().BoolVar(&settings, "delete-settings", false, "also delete the settings, passwords, logs and local safety copies")
	c.Flags().BoolVar(&yes, "yes", false, "do not ask")
	c.RunE = func(c *cobra.Command, _ []string) error {
		dir := a.eng.Paths.ConfigDir
		if !settings {
			if err := a.confirm(c.Context(), yes, "Remove Snapback and its schedule from this server? The settings in "+dir+" and all backups in storage stay."); err != nil {
				return err
			}
		} else if err := a.confirmDelete(c); err != nil {
			return err
		}
		removed, err := a.m.Uninstall(c.Context(), settings)
		for _, r := range removed {
			fmt.Fprintln(a.out, "Removed", r)
		}
		if err == nil && !settings {
			fmt.Fprintf(a.out, "The settings and passwords are still in %s\n", dir)
		}
		return err
	}
	return c
}

func (a *app) confirmDelete(c *cobra.Command) error {
	if !a.tty {
		return usage("--delete-settings needs a terminal, because the name of this server has to be typed")
	}
	cfg, _, err := a.settings()
	name := cfg.Server.Name
	if name == "" || err != nil {
		name = "delete"
	}
	text, err := a.ask(c.Context(), fmt.Sprintf("The settings hold the backup passwords. Without a copy of them, nobody can open the backups again. "+
		"The settings, logs and safety copies on this server are deleted; the backups in storage stay. Type %s to go on", name), false)
	if err == nil && text != name {
		err = errCancelled
	}
	return err
}
