package manage

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/update"
	"github.com/DevWizardHQ/snapback/internal/v1"
)

// Snapback 2 has this name as long as v1 is in charge.
const besideName = "snapback-v2"

const module = "github.com/DevWizardHQ/snapback"

type Existing int

const (
	Nothing Existing = iota
	V1Script
	V2Program
	Foreign
)

// LookAt tells what a file is without running it.
func LookAt(file string) (Existing, error) {
	st, err := os.Stat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, err := os.Lstat(file); err == nil {
			return Foreign, nil // a link to nowhere
		}
		return Nothing, nil
	case err != nil:
		return Foreign, err
	case !st.Mode().IsRegular():
		return Foreign, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return Foreign, err
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, 4<<10))
	if err != nil {
		return Foreign, err
	}
	if bytes.HasPrefix(head, []byte("#!/bin/bash\n# Snapback v1.")) {
		return V1Script, nil
	}
	if info, err := buildinfo.Read(f); err == nil && info.Main.Path == module {
		return V2Program, nil
	}
	return Foreign, nil
}

// SelfInstall puts the running program in dir. Beside v1 it gets another name, because v1's cron line starts "snapback".
func (m *Manager) SelfInstall(ctx context.Context, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, "snapback")
	found, err := LookAt(target)
	if err != nil {
		return "", err
	}
	if found == V1Script {
		target = filepath.Join(dir, besideName)
		if found, err = LookAt(target); err != nil {
			return "", err
		}
		if found == V2Program {
			found = Nothing
		}
	}
	if same(m.Self, target) {
		return target, nil
	}
	if found == Foreign {
		return "", fmt.Errorf("%s is not Snapback, so nothing was changed; move it away, or install to another folder", target)
	}
	file, err := update.CopyBeside(m.Self, dir)
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	if found == V2Program {
		in := m.install()
		in.Binary = target
		return target, in.Replace(ctx, file, engine.Version)
	}
	if err := update.Try(ctx, m.Eng.Runner, file, engine.Version); err != nil {
		return "", err
	}
	return target, os.Rename(file, target)
}

func same(a, b string) bool {
	x, errX := os.ReadFile(a)
	y, errY := os.ReadFile(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

// Command is what the person types to start this program.
func (m *Manager) Command() string {
	if filepath.Base(m.Self) == besideName {
		return besideName
	}
	return "snapback"
}

func cronName(binary string) string {
	if filepath.Base(binary) == besideName {
		return filepath.Join(filepath.Dir(binary), "snapback")
	}
	return binary
}

// cronBinary is what cron starts: the name snapback only when it is v2, and not the script of v1 or nothing.
func (m *Manager) cronBinary() string {
	if filepath.Base(m.Self) == besideName {
		if found, _ := LookAt(m.Binary); found != V2Program {
			return m.Self
		}
	}
	return m.Binary
}

// takeName gives this program the name of v1's script, which is kept in the state folder.
func (m *Manager) takeName() (undo, done func() error, err error) {
	nothing := func() error { return nil }
	if filepath.Base(m.Self) != besideName {
		return nothing, nothing, nil
	}
	self, name := m.Self, filepath.Join(filepath.Dir(m.Self), "snapback")
	found, err := LookAt(name)
	if err != nil {
		return nil, nil, err
	}
	if found != V1Script && found != Nothing {
		return nil, nil, fmt.Errorf("%s is not the script of v1", name)
	}
	aside := filepath.Join(filepath.Dir(self), ".snapback-v1")
	if found == V1Script {
		kept := filepath.Join(m.Eng.Paths.StateDir, "v1")
		if err := os.MkdirAll(kept, 0o700); err != nil {
			return nil, nil, err
		}
		if err := update.CopyFile(name, filepath.Join(kept, "snapback"), 0o600); err != nil {
			return nil, nil, err
		}
		_ = os.Remove(aside)
		if err := os.Link(name, aside); err != nil {
			return nil, nil, err
		}
	}
	if err := os.Rename(self, name); err != nil {
		return nil, nil, errors.Join(err, os.RemoveAll(aside))
	}
	m.Self = name
	return func() error {
			m.Self = self
			err := os.Rename(name, self)
			if found == V1Script {
				err = errors.Join(err, os.Rename(aside, name))
			}
			return err
		}, func() error {
			return os.RemoveAll(aside)
		}, nil
}

// ActivateV1 lets the new job run instead of v1, and returns where the old settings are kept.
// A step that fails takes back the ones before it.
func (m *Manager) ActivateV1(ctx context.Context, f v1.Found) (string, error) {
	c, _, _, err := m.Settings()
	if err != nil {
		return "", err
	}
	j := c.Jobs[v1.JobName]
	if !j.Encryption.Saved {
		return "", fmt.Errorf("nobody has proved yet that the backup password is saved; make one with: %s job edit %s --encryption password", m.Command(), v1.JobName)
	}
	if f.CronLine != "" && j.Schedule == "" {
		return "", fmt.Errorf("v1 runs on a schedule, but job %s has none; set it with: %s job edit %s --schedule \"0 2 * * *\". v1 stays in charge", v1.JobName, m.Command(), v1.JobName)
	}
	stays := errors.New("v1 stays in charge")
	enable := func(on bool) error {
		return m.changeJob(v1.JobName, func(j *config.Job) error { j.Enabled = on; return nil })
	}
	if err := enable(true); err != nil {
		return "", errors.Join(err, stays)
	}
	undo, done, err := m.takeName()
	if err != nil {
		return "", errors.Join(err, enable(false), stays)
	}
	if err = m.ApplySchedule(ctx); err == nil {
		err = v1.RemoveCronLine(ctx, f, m.Eng.Runner)
	}
	if err != nil {
		back := context.WithoutCancel(ctx)
		return "", errors.Join(err, enable(false), undo(), m.ApplySchedule(back), stays)
	}
	old := f.ConfigPath + ".v1"
	if err := errors.Join(done(), os.Chmod(f.ConfigPath, 0o600), os.Rename(f.ConfigPath, old)); err != nil {
		return "", fmt.Errorf("Snapback 2 is in charge now, but not everything of v1 could be put away: %w", err)
	}
	return old, nil
}
