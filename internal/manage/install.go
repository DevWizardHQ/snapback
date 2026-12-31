package manage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/schedule"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/update"
)

// Earlier is the version that Rollback returns to.
type Earlier struct {
	update.Saved
	LosesSettings bool // it cannot read the present settings, so its own ones come back
}

func (m *Manager) step(phase, item string, done, total int64) {
	if m.Eng.Progress != nil {
		m.Eng.Progress(engine.Step{Phase: phase, Item: item, Done: done, Total: total})
	}
}

func (m *Manager) waiting() { m.step("install", engine.Waiting, 0, 0) }

func (m *Manager) install() update.Install {
	return update.Install{Paths: m.Eng.Paths, Binary: m.Self, Run: m.Eng.Runner, Waiting: m.waiting}
}

func (m *Manager) FindUpdate(ctx context.Context) (*update.Release, error) {
	return m.Updates.Newest(ctx, engine.Version)
}

func (m *Manager) Update(ctx context.Context, version string) error {
	file, err := m.Updates.Download(ctx, version, filepath.Dir(m.Self), func(done, total int64) { m.step("download", "version "+version, done, total) })
	if err != nil {
		return err
	}
	m.step("install", "", 0, 0)
	return m.install().Replace(ctx, file, version)
}

// Previous returns nil when no earlier version is kept.
func (m *Manager) Previous() (*Earlier, error) {
	s, err := m.install().Previous()
	if err != nil || s == nil {
		return nil, err
	}
	loses, err := m.install().LosesSettings()
	return &Earlier{*s, loses}, err
}

func (m *Manager) Rollback(ctx context.Context) (settingsReplaced bool, err error) {
	m.step("install", "", 0, 0)
	return m.install().Rollback(ctx)
}

// Uninstall returns what it removed. Backups in storage always stay.
func (m *Manager) Uninstall(ctx context.Context, settings bool) ([]string, error) {
	p := m.Eng.Paths
	unlock, err := state.Lock(ctx, p, m.waiting)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := schedule.Install(ctx, p, nil, m.Binary, m.Eng.Runner); err != nil {
		return nil, fmt.Errorf("the cron entries cannot be removed, so nothing was changed: %w", err)
	}
	if err := os.Remove(m.Self); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("this user may not remove the program; run it with sudo: %w", err)
		}
		if again := m.ApplySchedule(ctx); !errors.Is(again, config.ErrNoConfig) {
			err = errors.Join(err, again)
		}
		return nil, err
	}
	removed, gone := []string{"the cron entries", m.Self}, []string{p.Previous()}
	if settings {
		removed = append(removed, "the settings in "+p.ConfigDir)
		gone = append(gone, filepath.Join(p.ConfigDir, ".lock"), filepath.Join(p.ConfigDir, "config.conf.v1"), p.StateDir)
		for _, f := range []string{p.Config(), p.Secrets(), m.Log.path} {
			found, _ := filepath.Glob(f + "*")
			gone = append(gone, found...)
		}
	}
	var failed []error
	for _, f := range gone {
		failed = append(failed, os.RemoveAll(f))
	}
	if settings {
		// Files of Snapback 1 may still be there, and then the folders stay.
		_ = os.Remove(p.LogDir)
		_ = os.Remove(p.ConfigDir)
	}
	return removed, errors.Join(failed...)
}

// Text says what going back means, before it is done.
func (e *Earlier) Text() string {
	if !e.LosesSettings {
		return fmt.Sprintf("Version %s comes back. The settings stay as they are.", e.Version)
	}
	return fmt.Sprintf("Version %s comes back. It cannot read the present settings, so the settings of %s come back too: "+
		"jobs, passwords and destinations changed since then are lost to it. The present settings are kept beside them.", e.Version, e.When.Local().Format(time.DateOnly))
}
