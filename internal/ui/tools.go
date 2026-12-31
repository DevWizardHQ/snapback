package ui

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/manage"
)

type installedMsg struct{ err error }

// execute gives the terminal to a command, so that the person can read and answer it.
var execute = func(command string, done func(error) tea.Msg) tea.Cmd {
	script := "echo; (" + command + "); code=$?\n[ $code = 0 ] || { printf '\\nThat did not work. Press enter to go back to Snapback. '; read -r _; }\nexit $code"
	return tea.ExecProcess(exec.Command("sh", "-c", script), done)
}

func installCommand(tools []manage.Tool) string {
	var all []string
	for _, t := range tools {
		if t.Command != "" {
			all = append(all, t.Command)
		}
	}
	if len(all) == 1 {
		return all[0]
	}
	for i := range all {
		all[i] = "(" + all[i] + ")"
	}
	return strings.Join(all, " && ")
}

func install(tools []manage.Tool, done func(error) tea.Msg) tea.Cmd {
	command := installCommand(tools)
	if command == "" {
		return nil
	}
	return ask("Run this command now?\n\n"+command, "Install", execute(command, done))
}

// clientPage is a page of a form that appears when the client of a database is missing.
func clientPage(u *env, kind *string, skip func() bool) page {
	var choice string
	var failed error
	ran := false
	missing := func() []manage.Tool { return u.m.MissingClients(*kind) }
	p := page{title: "Database", busy: "Looking…", skip: func() bool { return skip() || len(missing()) == 0 }}
	p.info = func() string {
		var lines []string
		for _, t := range missing() {
			lines = append(lines, warn(clean(t.Problem)))
		}
		if command := installCommand(missing()); command != "" {
			lines = append(lines, "", "This installs it:", "", bold.Render(clean(command)))
		}
		return strings.Join(lines, "\n")
	}
	p.fields = one(func() huh.Field {
		var options []huh.Option[string]
		if installCommand(missing()) != "" {
			options = append(options, huh.NewOption("Install it now", "install"))
		}
		return pick("Snapback needs this program to back up the database", "", &choice,
			append(options, huh.NewOption("I have installed it, check again", "check"), huh.NewOption("Go on without it", "skip"))...)
	})
	p.open = func(next tea.Msg) tea.Cmd {
		if choice != "install" || ran || len(missing()) == 0 {
			return nil
		}
		return execute(installCommand(missing()), func(err error) tea.Msg { ran, failed = true, err; return next })
	}
	p.check = func() job {
		err := failed
		ran, failed = false, nil
		return func(context.Context) (func(), error) {
			if left := missing(); err == nil && choice != "skip" && len(left) > 0 {
				err = errors.New("still missing: " + left[0].Problem)
			}
			return nil, err
		}
	}
	return p
}
