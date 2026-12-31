package manage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/schedule"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/update"
)

type Level int

const (
	Fine Level = iota
	Warning
	Bad
)

// Finding is one thing Doctor looked at. Fix is a command to type, or empty.
type Finding struct {
	Level  Level
	Name   string
	Detail string
	Fix    string
}

const (
	littleSpace = 500 << 20
	updateTime  = 20 * time.Second
)

var freeBytes = state.FreeBytes

// Typed is a command of this program as the person has to type it.
func (m *Manager) Typed(command string) string {
	if m.Eng.Paths.Root && os.Getenv("SUDO_USER") != "" {
		return "sudo " + m.Command() + " " + command
	}
	return m.Command() + " " + command
}

// Doctor looks at everything a backup needs. It changes no settings, but closes settings files
// that others can read, and storage gets a small test file that is deleted again.
func (m *Manager) Doctor(ctx context.Context, found func(Finding)) {
	add := func(l Level, name, detail, fix string) {
		found(Finding{l, name, m.Eng.Redactor.String(detail), fix})
	}
	c, _, warnings, err := m.Settings()
	switch {
	case errors.Is(err, config.ErrNeedRoot):
		add(Bad, "settings", err.Error(), "")
		return
	case err != nil:
		add(Bad, "settings", err.Error(), "")
	case len(warnings) > 0:
		add(Warning, "settings", strings.Join(warnings, "; "), "")
	default:
		add(Fine, "settings", "only their owner can read "+m.Eng.Paths.ConfigDir, "")
	}
	m.lookAtVersion(ctx, add)
	m.lookAtDisk(c, add)

	var kinds []string
	for _, j := range c.Jobs {
		for _, s := range j.Sources {
			kind := s.Type
			if s.Container != "" {
				kind = dbdump.Docker
			}
			if j.Enabled && !s.IsFiles() && !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
	}
	slices.Sort(kinds)
	missing := m.MissingTools(ctx, kinds...)
	for _, t := range missing {
		add(Bad, t.Name, t.Problem, t.Command)
	}
	if len(missing) == 0 {
		add(Fine, "programs", strings.Join(append([]string{"rclone", "cron"}, kinds...), ", "), "")
	}
	if err != nil {
		return
	}
	if len(c.Jobs) == 0 {
		add(Warning, "jobs", "there is no job, so nothing is backed up", m.Typed("job add --help"))
		return
	}
	if m.Eng.Runner.Look("crontab") == nil {
		same, err := schedule.Matches(ctx, m.Eng.Paths, c.Jobs, m.cronBinary(), m.Eng.Runner)
		switch {
		case err != nil:
			add(Bad, "schedule", err.Error(), "")
		case same:
			add(Fine, "schedule", "cron has the times of the settings", "")
		default:
			add(Bad, "schedule", "what cron starts differs from the settings", m.Typed("schedule apply"))
		}
	}
	m.lookAtJobs(ctx, add)
}

type adder func(l Level, name, detail, fix string)

func (m *Manager) lookAtVersion(ctx context.Context, add adder) {
	ctx, cancel := context.WithTimeout(ctx, updateTime)
	defer cancel()
	r, err := m.FindUpdate(ctx)
	switch {
	case errors.Is(err, update.ErrOwnBuild):
		add(Fine, "version", engine.Version+", built by yourself", "")
	case err != nil:
		add(Warning, "version", engine.Version+"; whether there is a newer one is not known: "+err.Error(), "")
	case r != nil:
		add(Warning, "version", engine.Version+"; "+r.Version+" is available", m.Typed("update"))
	default:
		add(Fine, "version", engine.Version+" is the newest", "")
	}
}

func (m *Manager) lookAtDisk(c config.Config, add adder) {
	dirs := []string{m.Eng.Paths.StateDir}
	if c.WorkDir != "" {
		dirs = append(dirs, c.WorkDir)
	}
	for _, dir := range dirs {
		at := dir
		for _, err := os.Stat(at); err != nil && at != filepath.Dir(at); _, err = os.Stat(at) {
			at = filepath.Dir(at)
		}
		free, err := freeBytes(at)
		switch {
		case err != nil:
			add(Bad, "disk", err.Error(), "")
		case free < littleSpace:
			add(Warning, "disk", "only "+engine.SizeText(free)+" are free for "+dir, "")
		default:
			add(Fine, "disk", engine.SizeText(free)+" are free for "+dir, "")
		}
	}
}

func (m *Manager) lookAtJobs(ctx context.Context, add adder) {
	now := m.Eng.Now()
	jobs, err := m.Overview(now)
	if err != nil {
		add(Bad, "history", err.Error(), "")
	}
	running := state.Running(m.Eng.Paths)
	for _, s := range jobs {
		name := "job " + s.Name
		if s.chosen() {
			s.Last = s.Good
		}
		switch {
		case !s.Job.Enabled:
			add(Warning, name, "it is disabled, so it makes no backups", m.Typed("job enable "+s.Name))
			continue
		case s.Overdue && running:
			add(Fine, name, "a backup, prune or restore is running now", "")
		case s.Silent(now):
			add(Bad, name, "a backup is overdue; is the cron service of this server running?", m.Typed("backup "+s.Name))
		case s.Last != nil && s.Last.Result != manifest.Complete:
			add(Bad, name, fmt.Sprintf("the last backup, of %s, is %s", timeText(s.Last), s.Last.Result), m.Typed("logs"))
		case s.Last != nil && len(s.Last.FailedCopies) > 0:
			add(Bad, name, fmt.Sprintf("the last backup, of %s, is not in every destination: %s", timeText(s.Last), engine.CopyFailures(s.Last.FailedCopies)), m.Typed("backup "+s.Name))
		case s.Last == nil:
			add(Fine, name, "it has made no backup yet", "")
		default:
			add(Fine, name, "the last backup, of "+timeText(s.Last)+", is complete", "")
		}
		if t := s.Test; t != nil {
			at := t.Started.Local().Format("2006-01-02 15:04")
			switch t.Result {
			case state.TestFailed:
				add(Bad, name, "the restore test of "+at+" failed: "+t.Error, m.Typed("restore-test "+s.Name))
			case state.TestSkipped:
				add(Warning, name, "the restore test of "+at+" was skipped: "+t.Error, m.Typed("restore-test "+s.Name))
			default:
				add(Fine, name, "the restore test of "+at+" was good", "")
			}
		}
		if s.TestLate(now) {
			add(Warning, name, "its restore test did not run when it should have", m.Typed("restore-test "+s.Name))
		}
		for _, c := range m.Eng.TestJob(ctx, s.Name) {
			if c.Err != nil {
				add(Bad, s.Name+": "+c.Name, c.Err.Error(), "")
			} else {
				add(Fine, s.Name+": "+c.Name, "", "")
			}
		}
	}
}

func timeText(r *state.Run) string { return r.Started.Local().Format("2006-01-02 15:04") }
