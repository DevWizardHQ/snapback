package manage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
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
	jobTime     = time.Minute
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

// Doctor looks at everything a backup needs. It changes nothing except the access rights of the settings files.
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
	m.lookAtDisk(add)

	var kinds []string
	for _, j := range c.Jobs {
		for _, s := range j.Sources {
			if !s.IsFiles() && !slices.Contains(kinds, s.Type) {
				kinds = append(kinds, s.Type)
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
		add(Warning, "jobs", "there is no job, so nothing is backed up", m.Typed("job add"))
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

func (m *Manager) lookAtDisk(add adder) {
	dir := m.Eng.Paths.StateDir
	free, err := freeBytes(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		add(Bad, "disk", err.Error(), "")
	case free < littleSpace:
		add(Bad, "disk", "only "+engine.SizeText(free)+" are free for "+dir, "")
	default:
		add(Fine, "disk", engine.SizeText(free)+" are free for "+dir, "")
	}
}

func (m *Manager) lookAtJobs(ctx context.Context, add adder) {
	jobs, err := m.Overview(m.Eng.Now())
	if err != nil {
		add(Bad, "history", err.Error(), "")
	}
	for _, s := range jobs {
		name := "job " + s.Name
		switch {
		case !s.Job.Enabled:
			add(Warning, name, "it is disabled, so it makes no backups", m.Typed("job enable "+s.Name))
		case s.Last != nil && s.Last.Result != manifest.Complete:
			add(Bad, name, fmt.Sprintf("the last backup, of %s, is %s", s.Last.Started.Local().Format("2006-01-02 15:04"), s.Last.Result), m.Typed("logs"))
		case s.Overdue:
			add(Bad, name, "a backup is overdue; is the cron service of this server running?", m.Typed("backup "+s.Name))
		case s.Last == nil:
			add(Fine, name, "it has made no backup yet", "")
		default:
			add(Fine, name, "the last backup, of "+s.Last.Started.Local().Format("2006-01-02 15:04")+", is complete", "")
		}
		m.lookAtJob(ctx, s.Name, add)
	}
}

func (m *Manager) lookAtJob(ctx context.Context, job string, add adder) {
	ctx, cancel := context.WithTimeout(ctx, jobTime)
	defer cancel()
	for _, c := range m.Eng.TestJob(ctx, job) {
		if c.Err != nil {
			add(Bad, job+": "+c.Name, c.Err.Error(), "")
		} else {
			add(Fine, job+": "+c.Name, "", "")
		}
	}
}
