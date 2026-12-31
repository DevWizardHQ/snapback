package ui

import (
	"path/filepath"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
)

func TestEditCommands(t *testing.T) {
	u := shopUI(t)
	part(u, "Commands").wait("Before each backup", "After a good backup").typeText("echo a").press("enter").typeText("echo b").press("enter", "enter").typeText("echo c").press("enter")
	u.wait("Minutes").press("enter").wait("▸ Commands", "before, after success, always")
	if got, want := u.job("shop").Commands, (config.Commands{Before: "echo a", Success: "echo b", Always: "echo c"}); got != want {
		t.Errorf("got %+v", got)
	}
}

func TestImportShowsCommands(t *testing.T) {
	u := shopUI(t)
	setJob(t, u.m, "shop", func(j *config.Job) { j.Commands.Always = "reboot now" })
	file := filepath.Join(u.w.Home, "s.toml")
	must(t, u.m.Export(file, ""))
	setJob(t, u.m, "shop", func(j *config.Job) { j.Commands = config.Commands{} })
	u.press("s").wait("Import settings").press("down", "down", "down", "down").wait("▸ Import").press("enter").wait("Settings file").typeText(file).press("enter")
	u.wait("This file brings commands", "reboot now").press("enter").wait("Go on?").press("y").wait("The settings are loaded")
	if u.job("shop").Commands.Always != "reboot now" {
		t.Errorf("got %+v", u.job("shop").Commands)
	}
}
