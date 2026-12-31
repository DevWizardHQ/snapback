package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/state"
)

const program = "snapback"

type Install struct {
	Paths   paths.Paths
	Binary  string // the installed program, or a link to it
	Run     runner.Runner
	Waiting func() // called when a backup has to end first
}

// Saved is the version kept from before the last update.
type Saved struct {
	Version  string    `json:"version"`
	Settings int       `json:"settings"` // the newest settings format it reads
	When     time.Time `json:"when"`
}

func (in Install) kept(name string) string { return filepath.Join(in.Paths.Previous(), name) }

// Previous returns nil when no earlier version is kept.
func (in Install) Previous() (*Saved, error) {
	b, err := os.ReadFile(in.kept("info.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Saved
	return &s, json.Unmarshal(b, &s)
}

// Replace puts file in the place of the installed program, and keeps that one.
func (in Install) Replace(ctx context.Context, file, version string) error {
	defer os.Remove(file)
	if err := Try(ctx, in.Run, file, version); err != nil {
		return err
	}
	return in.locked(ctx, func(binary string) error { return in.swap(ctx, binary, file, version) })
}

func (in Install) locked(ctx context.Context, f func(binary string) error) error {
	binary, err := filepath.EvalSymlinks(in.Binary)
	if err != nil {
		return err
	}
	unlock, err := state.Lock(ctx, in.Paths, in.Waiting)
	if err != nil {
		return err
	}
	defer unlock()
	return f(binary)
}

// swap never leaves the server without a working program: the old one is kept before the new one gets its name.
func (in Install) swap(ctx context.Context, binary, file, version string) (err error) {
	undo, err := in.keep(ctx, binary)
	if err != nil {
		return fmt.Errorf("the present version cannot be kept, so nothing was changed: %w", err)
	}
	defer func() {
		undo(err == nil)
	}()
	if err := os.Rename(file, binary); err != nil {
		return needsRights(err)
	}
	syncDir(filepath.Dir(binary))
	if err := Try(context.WithoutCancel(ctx), in.Run, binary, version); err != nil {
		return errors.Join(err, putBack(in.kept(program), binary))
	}
	return nil
}

func putBack(from, binary string) error {
	temp, err := CopyBeside(from, filepath.Dir(binary))
	if err != nil {
		return err
	}
	return os.Rename(temp, binary)
}

// CopyBeside makes a program with a temporary name in dir.
func CopyBeside(from, dir string) (string, error) {
	f, err := os.CreateTemp(dir, tempPrefix)
	if err != nil {
		return "", needsRights(err)
	}
	_ = f.Close()
	if err := CopyFile(from, f.Name(), 0o755); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// keep copies the installed program and its settings to the folder "previous". undo(false) takes that back.
func (in Install) keep(ctx context.Context, binary string) (undo func(ok bool), err error) {
	dir := in.Paths.Previous()
	fresh, old := dir+".new", dir+".old"
	defer func() {
		if err != nil {
			_ = os.RemoveAll(fresh)
		}
	}()
	if err := errors.Join(os.RemoveAll(fresh), os.RemoveAll(old), os.Mkdir(fresh, 0o700)); err != nil {
		return nil, err
	}
	s, err := ask(ctx, in.Run, binary)
	if err != nil {
		// A damaged program can still be replaced.
		s = Saved{Version: "unknown", Settings: config.CurrentVersion}
	}
	s.When = time.Now().UTC().Truncate(time.Second)
	info, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(CopyFile(binary, filepath.Join(fresh, program), 0o700), config.WriteFile(filepath.Join(fresh, "info.json"), info)); err != nil {
		return nil, err
	}
	for _, f := range in.settings() {
		if err := CopyFile(f, filepath.Join(fresh, filepath.Base(f)), 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	syncDir(fresh)
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.Rename(fresh, dir); err != nil {
		return nil, errors.Join(err, os.Rename(old, dir))
	}
	syncDir(filepath.Dir(dir))
	return func(ok bool) {
		if !ok {
			_ = os.RemoveAll(dir)
			_ = os.Rename(old, dir)
		}
		_ = os.RemoveAll(old)
	}, nil
}

func (in Install) settings() []string { return []string{in.Paths.Config(), in.Paths.Secrets()} }

// LosesSettings tells whether the kept version cannot read the present settings, so that its own ones come back.
func (in Install) LosesSettings() (bool, error) {
	s, err := in.Previous()
	if err != nil || s == nil {
		return false, err
	}
	b, err := os.ReadFile(in.Paths.Config())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var head struct {
		Version int `toml:"version"`
	}
	if err := toml.Unmarshal(b, &head); err != nil {
		return false, fmt.Errorf("%s cannot be read", in.Paths.Config())
	}
	return head.Version > s.Settings, nil
}

// Rollback changes places between the installed and the kept version.
func (in Install) Rollback(ctx context.Context) (settingsReplaced bool, err error) {
	err = in.locked(ctx, func(binary string) (err error) {
		s, err := in.Previous()
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("no earlier version is kept, so there is nothing to go back to")
		}
		file, err := CopyBeside(in.kept(program), filepath.Dir(binary))
		if err != nil {
			return err
		}
		defer os.Remove(file)
		if settingsReplaced, err = in.LosesSettings(); err != nil {
			return err
		}
		if settingsReplaced {
			now, err := ask(ctx, in.Run, binary)
			if err != nil {
				return err
			}
			undo, err := in.oldSettings(now.Version)
			if err != nil {
				return err
			}
			if err := in.swapTo(ctx, binary, file, s.Version); err != nil {
				return errors.Join(err, undo())
			}
			return nil
		}
		return in.swapTo(ctx, binary, file, s.Version)
	})
	return settingsReplaced && err == nil, err
}

func (in Install) swapTo(ctx context.Context, binary, file, version string) error {
	if err := Try(ctx, in.Run, file, version); err != nil {
		return err
	}
	return in.swap(ctx, binary, file, version)
}

// oldSettings brings the kept settings back. The present ones stay beside them, with the version in their name.
func (in Install) oldSettings(version string) (undo func() error, err error) {
	var undone []func() error
	undo = func() error {
		var errs []error
		for _, f := range undone {
			errs = append(errs, f())
		}
		return errors.Join(errs...)
	}
	for _, f := range in.settings() {
		aside := f + "." + version
		if err := os.Rename(f, aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.Join(err, undo())
		} else if err == nil {
			undone = append(undone, func() error { return os.Rename(aside, f) })
		}
		if err := CopyFile(in.kept(filepath.Base(f)), f, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.Join(err, undo())
		}
	}
	return undo, nil
}

// CopyFile returns after the copy is on the disk.
func CopyFile(from, to string, mode fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Chmod(mode), out.Sync(), out.Close())
}

// syncDir makes a new name survive a power cut.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
