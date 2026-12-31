package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/retention"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// incomplete means that there is a backup, but not all of it or not everywhere, or that it could not be tested.
func incomplete(err error) bool {
	return errors.Is(err, engine.ErrPartial) || errors.Is(err, engine.ErrCopy) || errors.Is(err, engine.ErrTestSkipped)
}

func timeText(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

func (a *app) backupCmd() *cobra.Command {
	var all bool
	var o engine.BackupOptions
	c := &cobra.Command{Use: "backup [job]", Short: "Back up now", Args: cobra.MaximumNArgs(1)}
	c.Flags().BoolVar(&all, "all", false, "run every enabled job")
	c.Flags().StringVar(&o.Only, "only", "", "only \"db\" or only \"files\"")
	c.Flags().BoolVar(&o.Scheduled, "scheduled", false, "print errors only (used by cron)")
	c.RunE = func(c *cobra.Command, args []string) error {
		a.quiet = o.Scheduled
		if !all {
			job, err := a.oneJob(args)
			if err != nil {
				return err
			}
			return a.backup(c.Context(), job, o)
		}
		if len(args) > 0 {
			return usage("name a job or use --all, not both")
		}
		cfg, _, err := a.settings()
		if err != nil {
			return err
		}
		var failed []string
		var partial []error
		for _, name := range manage.Sorted(cfg.Jobs) {
			if !cfg.Jobs[name].Enabled {
				continue
			}
			err := a.backup(c.Context(), name, o)
			if err == nil {
				continue
			}
			if err = fmt.Errorf("%s: %w", name, err); incomplete(err) {
				partial = append(partial, err)
			} else {
				failed = append(failed, err.Error())
			}
		}
		if len(failed) > 0 {
			for _, p := range partial {
				failed = append(failed, p.Error())
			}
			return errors.New(strings.Join(failed, "\n"))
		}
		return errors.Join(partial...)
	}
	return c
}

func (a *app) backup(ctx context.Context, job string, o engine.BackupOptions) error {
	m, err := a.eng.Backup(ctx, job, o)
	if m.Result != "" {
		a.say("%s: %s backup %s, %s", job, m.Result, m.ID, engine.SizeText(m.Size))
		for _, w := range m.Warnings {
			a.warn("%s", w)
		}
	}
	return err
}

type locationFlags struct{ destination, server string }

func (l *locationFlags) add(c *cobra.Command) {
	c.Flags().StringVar(&l.destination, "destination", "", "look in this destination")
	c.Flags().StringVar(&l.server, "server", "", "look at another server's backups (its folder name)")
}

func (l *locationFlags) location(a *app, job string) (engine.Location, error) {
	out := engine.Location{Destination: l.destination, Server: l.server, Job: job}
	if l.server != "" && l.destination == "" {
		var err error
		out.Destination, err = a.onlyDestination("")
		return out, err
	}
	return out, nil
}

func (a *app) onlyDestination(name string) (string, error) {
	c, _, err := a.settings()
	if err != nil {
		return "", err
	}
	names := manage.Sorted(c.Destinations)
	switch {
	case name != "" && slices.Contains(names, name):
		return name, nil
	case name != "":
		return "", fmt.Errorf("destination %q does not exist", name)
	case len(names) == 1:
		return names[0], nil
	case len(names) == 0:
		return "", errors.New("there is no destination yet; make one with: snapback destination add")
	}
	return "", usage("choose one with --destination: %s", strings.Join(names, ", "))
}

type listedBackup struct {
	manifest.Manifest
	Pinned bool   `json:"pinned"`
	Broken string `json:"broken,omitempty"`
}

type listed struct {
	Destination string           `json:"destination,omitempty"`
	Server      string           `json:"server,omitempty"`
	Job         string           `json:"job"`
	Backups     []listedBackup   `json:"backups"`
	Incomplete  []storage.Object `json:"incomplete,omitempty"`
	V1          []storage.Object `json:"v1,omitempty"`
}

func (a *app) listCmd() *cobra.Command {
	var l locationFlags
	var everywhere, asJSON bool
	c := &cobra.Command{Use: "list [job]", Short: "List backups", Args: cobra.MaximumNArgs(1)}
	l.add(c)
	c.Flags().BoolVar(&everywhere, "all-servers", false, "list every server found in the destination")
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	c.RunE = func(c *cobra.Command, args []string) error {
		places, err := a.places(c.Context(), args, l, everywhere)
		if err != nil {
			return err
		}
		out := []listed{}
		for _, p := range places {
			found, err := a.eng.List(c.Context(), p)
			if err != nil {
				return fmt.Errorf("%s: %w", p.Job, err)
			}
			item := listed{Destination: p.Destination, Server: p.Server, Job: p.Job, Backups: []listedBackup{}, Incomplete: found.Incomplete, V1: found.V1}
			for _, e := range found.Entries {
				item.Backups = append(item.Backups, listedBackup{e.Manifest, e.Pinned, e.Broken})
			}
			out = append(out, item)
		}
		if asJSON {
			enc := json.NewEncoder(a.out)
			enc.SetIndent("", "  ")
			return enc.Encode(out)
		}
		a.printList(out)
		return nil
	}
	return c
}

func (a *app) places(ctx context.Context, args []string, l locationFlags, everywhere bool) ([]engine.Location, error) {
	if !everywhere && l.server == "" {
		c, _, err := a.settings()
		if err != nil {
			return nil, err
		}
		names := args
		if len(names) == 0 {
			names = manage.Sorted(c.Jobs)
		}
		if len(names) == 0 {
			return nil, errors.New("there is no job yet; to look for other servers use --all-servers")
		}
		var out []engine.Location
		for _, n := range names {
			out = append(out, engine.Location{Destination: l.destination, Job: n})
		}
		return out, nil
	}
	destination, err := a.onlyDestination(l.destination)
	if err != nil {
		return nil, err
	}
	found, err := a.eng.Browse(ctx, destination)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(found, func(f engine.Location) bool {
		return l.server != "" && f.Server != l.server || len(args) > 0 && f.Job != args[0]
	}), nil
}

func (a *app) printList(all []listed) {
	if len(all) == 0 {
		fmt.Fprintln(a.out, "No backups found.")
	}
	for i, l := range all {
		if i > 0 {
			fmt.Fprintln(a.out)
		}
		fmt.Fprintln(a.out, runner.Clean(strings.TrimPrefix(l.Server+" / "+l.Job, " / ")))
		w := tabwriter.NewWriter(a.out, 2, 0, 2, ' ', 0)
		for _, b := range l.Backups {
			status := b.Result
			if b.Broken != "" {
				status = "broken: " + b.Broken
			}
			if b.Pinned {
				status += ", pinned"
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", runner.Clean(b.ID), timeText(b.Started), engine.SizeText(b.Size), runner.Clean(status))
		}
		for _, o := range l.Incomplete {
			fmt.Fprintf(w, "  %s\t%s\t%s\tincomplete upload\n", runner.Clean(o.Name), timeText(o.ModTime), engine.SizeText(o.Size))
		}
		for _, o := range l.V1 {
			fmt.Fprintf(w, "  %s\t%s\t%s\tv1\n", runner.Clean(o.Name), timeText(o.ModTime), engine.SizeText(o.Size))
		}
		_ = w.Flush()
		if len(l.Backups)+len(l.Incomplete)+len(l.V1) == 0 {
			fmt.Fprintln(a.out, "  no backups yet")
		}
	}
}

func (a *app) downloadCmd() *cobra.Command {
	var l locationFlags
	c := &cobra.Command{Use: "download <job> <id> [folder]", Short: "Save a backup, still encrypted, in a folder", Args: cobra.RangeArgs(2, 3)}
	l.add(c)
	c.RunE = func(c *cobra.Command, args []string) error {
		dir := "."
		if len(args) == 3 {
			dir = args[2]
		}
		at, err := l.location(a, args[0])
		if err != nil {
			return err
		}
		path, err := a.eng.Download(c.Context(), at, args[1], dir)
		if err == nil {
			a.say("Saved %s", path)
		}
		return err
	}
	return c
}

func (a *app) verifyCmd() *cobra.Command {
	var l locationFlags
	c := &cobra.Command{Use: "verify <job> <id>", Short: "Download a backup and check it is intact", Args: cobra.ExactArgs(2)}
	l.add(c)
	c.RunE = func(c *cobra.Command, args []string) error {
		at, err := l.location(a, args[0])
		if err != nil {
			return err
		}
		if err := a.eng.Verify(c.Context(), at, args[1]); err != nil {
			return err
		}
		a.say("%s is intact", args[1])
		return nil
	}
	return c
}

func (a *app) pinCmd(on bool) *cobra.Command {
	use, short, done := "pin", "Protect a backup from pruning", "%s is pinned"
	if !on {
		use, short, done = "unpin", "Let a backup be pruned again", "%s is no longer pinned"
	}
	return &cobra.Command{Use: use + " <job> <id>", Short: short, Args: cobra.ExactArgs(2), RunE: func(c *cobra.Command, args []string) error {
		if err := a.eng.Pin(c.Context(), args[0], args[1], on); err != nil {
			return err
		}
		a.say(done, args[1])
		return nil
	}}
}

func (a *app) pruneCmd() *cobra.Command {
	var dry, yes bool
	var destination string
	var v1 []string
	c := &cobra.Command{Use: "prune <job>", Short: "Delete backups no retention rule keeps", Args: cobra.MaximumNArgs(1)}
	c.Flags().BoolVar(&dry, "dry-run", false, "only show what would be deleted")
	c.Flags().BoolVar(&yes, "yes", false, "do not ask")
	c.Flags().StringVar(&destination, "destination", "", "prune only this destination of the job")
	c.Flags().StringArrayVar(&v1, "v1", nil, "delete this v1 ZIP instead (repeatable)")
	c.RunE = func(c *cobra.Command, args []string) error {
		job, err := a.oneJob(args)
		if err != nil {
			return err
		}
		if len(v1) > 0 {
			if dry {
				return usage("--v1 names the files itself; leave out --dry-run")
			}
			if err := a.confirm(c.Context(), yes, fmt.Sprintf("Delete %d v1 backups for good?", len(v1))); err != nil {
				return err
			}
			if err := a.eng.DeleteV1(c.Context(), job, v1); err != nil {
				return err
			}
			a.say("Deleted %d v1 backups", len(v1))
			return nil
		}
		return a.pruneAll(c.Context(), job, destination, dry, yes)
	}
	return c
}

func (a *app) pruneAll(ctx context.Context, job, only string, dry, yes bool) error {
	c, _, err := a.settings()
	if err != nil {
		return err
	}
	places := c.Jobs[job].Destinations
	if only != "" {
		if !slices.Contains(places, only) {
			return usage("job %s has no destination %s", job, only)
		}
		places = []string{only}
	}
	var failed []error
	for _, name := range places {
		if len(places) > 1 {
			fmt.Fprintf(a.out, "%s:\n", name)
		}
		err := a.prune(ctx, engine.Location{Job: job, Destination: name}, dry, yes)
		if errors.Is(err, errCancelled) || ctx.Err() != nil {
			return err
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(failed...)
}

func (a *app) prune(ctx context.Context, at engine.Location, dry, yes bool) error {
	plan, err := a.eng.PlanPrune(ctx, at, nil)
	if err != nil {
		return err
	}
	count := a.printPlan(plan)
	if dry || count == 0 {
		return nil
	}
	if err := a.confirm(ctx, yes, fmt.Sprintf("Delete %d backups for good?", count)); err != nil {
		return err
	}
	n, err := a.eng.Prune(ctx, at, plan)
	where := ""
	if at.Destination != "" {
		where = " in " + at.Destination
	}
	a.say("Deleted %d backups of %s%s", n, at.Job, where)
	return err
}

func (a *app) printPlan(p retention.Plan) (deletes int) {
	var kept int
	var keptSize, deletedSize int64
	w := tabwriter.NewWriter(a.out, 2, 0, 2, ' ', 0)
	for _, d := range p.Decisions {
		action, reasons := "KEEP", strings.Join(d.Reasons, ", ")
		if d.Keep {
			kept, keptSize = kept+1, keptSize+d.Backup.Size
		} else {
			action, deletes, deletedSize = "DELETE", deletes+1, deletedSize+d.Backup.Size
			if reasons == "" {
				reasons = "no rule keeps it"
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", action, timeText(d.Backup.Time), engine.SizeText(d.Backup.Size), reasons)
	}
	_ = w.Flush()
	fmt.Fprintf(a.out, "Keep %d (%s), delete %d (%s)\n", kept, engine.SizeText(keptSize), deletes, engine.SizeText(deletedSize))
	if p.OverLimitBytes > 0 {
		a.warn("still %s over the size limit", engine.SizeText(p.OverLimitBytes))
	}
	return deletes
}
