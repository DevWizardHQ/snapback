package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
)

func (a *app) restoreTestCmd() *cobra.Command {
	key := &secretFlags{name: "key", what: "private key"}
	r := engine.TestRequest{ID: engine.Latest}
	var scheduled bool
	c := &cobra.Command{Use: "restore-test <job> [id]", Short: "Load a backup into databases of its own, check it, and remove them again", Args: cobra.RangeArgs(1, 2)}
	key.add(c)
	c.Flags().StringVar(&r.Location.Destination, "destination", "", "take the backup from this destination")
	c.Flags().BoolVar(&scheduled, "scheduled", false, "print errors only (used by cron)")
	c.RunE = func(c *cobra.Command, args []string) error {
		a.quiet = scheduled
		r.Location.Job = args[0]
		if len(args) > 1 {
			r.ID = args[1]
		}
		cfg, _, err := a.settings()
		if err != nil {
			return err
		}
		j, ok := cfg.Jobs[args[0]]
		if !ok {
			return missingJob(args[0])
		}
		if key.given() || j.Encryption.Mode == "key" {
			text, err := key.get(c.Context(), a)
			if err != nil {
				return err
			}
			opener, err := manage.Unlock(text)
			if err != nil {
				return err
			}
			r.Opener = &opener
		}
		t, err := a.eng.RestoreTest(c.Context(), r)
		if err == nil {
			a.say("%s: backup %s can be restored", args[0], t.ID)
		}
		return err
	}
	return c
}
