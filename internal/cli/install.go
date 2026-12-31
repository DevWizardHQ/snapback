package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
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
