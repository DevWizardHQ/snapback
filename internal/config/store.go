package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
)

var (
	ErrNoConfig = errors.New("Snapback is not set up yet; run: snapback server init")
	ErrNeedRoot = errors.New("Snapback is installed for root on this server; run: sudo snapback")
)

type Store struct {
	paths   paths.Paths
	rootDir string
	program string
}

func NewStore(p paths.Paths) *Store {
	program, _ := os.Executable()
	return &Store{paths: p, rootDir: "/etc/snapback", program: program}
}

func (s *Store) Load() (Config, Secrets, []string, error) {
	var c Config
	var sec Secrets
	if _, err := os.Stat(s.paths.Config()); errors.Is(err, fs.ErrNotExist) {
		return c, sec, nil, s.missing()
	}
	var warnings []string
	for _, f := range []struct {
		path string
		into any
	}{{s.paths.Config(), &c}, {s.paths.Secrets(), &sec}} {
		tightened, err := tighten(f.path)
		if err != nil {
			return c, sec, nil, err
		}
		if tightened {
			warnings = append(warnings, fmt.Sprintf("%s could be read by other users; its permissions are fixed, consider changing the passwords", f.path))
		}
		if err := decode(f.path, f.into); err != nil {
			return c, sec, warnings, err
		}
	}
	if c.Version > CurrentVersion {
		return c, sec, warnings, fmt.Errorf("%s was created by a newer Snapback; update this one", s.paths.Config())
	}
	if err := c.Validate(); err != nil {
		return c, sec, warnings, fmt.Errorf("%s: %w", s.paths.Config(), err)
	}
	return c, sec, warnings, nil
}

func (s *Store) missing() error {
	if s.paths.Root || s.ownProgram() {
		return ErrNoConfig
	}
	if _, err := os.Stat(filepath.Join(s.rootDir, "config.toml")); err == nil || errors.Is(err, fs.ErrPermission) {
		return ErrNeedRoot
	}
	return ErrNoConfig
}

// ownProgram tells a separate Snapback in the user's home from the one that root installed for the server.
func (s *Store) ownProgram() bool {
	program, err := filepath.EvalSymlinks(s.program)
	if err != nil {
		return false
	}
	home, err := filepath.EvalSymlinks(filepath.Dir(s.paths.ConfigDir))
	return err == nil && strings.HasPrefix(program, home+string(filepath.Separator))
}

func tighten(path string) (bool, error) {
	st, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if st.Mode().Perm()&0o077 == 0 {
		return false, nil
	}
	return true, os.Chmod(path, 0o600)
}

func decode(path string, into any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// A newer version may have unknown keys, so its number is checked first.
	var head struct {
		Version int `toml:"version"`
	}
	if err := toml.Unmarshal(b, &head); err == nil && head.Version > CurrentVersion {
		return fmt.Errorf("%s was created by a newer Snapback; update this one", path)
	}
	dec := toml.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	err = dec.Decode(into)
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) && len(strict.Errors) > 0 {
		return fmt.Errorf("%s: unknown setting %v", path, strict.Errors[0].Key())
	}
	var syntax *toml.DecodeError
	if errors.As(err, &syntax) {
		line, _ := syntax.Position()
		return fmt.Errorf("%s: line %d is not valid", path, line)
	}
	return err
}

func (s *Store) Save(c Config, sec Secrets) error {
	c.Version = CurrentVersion
	if err := c.Validate(); err != nil {
		return err
	}
	if err := s.paths.Ensure(); err != nil {
		return err
	}
	secretBytes, err := toml.Marshal(sec)
	if err != nil {
		return err
	}
	configBytes, err := toml.Marshal(c)
	if err != nil {
		return err
	}
	if err := WriteFile(s.paths.Secrets(), secretBytes); err != nil {
		return err
	}
	return WriteFile(s.paths.Config(), configBytes)
}

func (s *Store) Update(fn func(*Config, *Secrets) error) error {
	if err := s.paths.Ensure(); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.paths.ConfigDir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	c, sec, _, err := s.Load()
	if err != nil && !errors.Is(err, ErrNoConfig) {
		return err
	}
	if err := fn(&c, &sec); err != nil {
		return err
	}
	return s.Save(c, sec)
}

// WriteFile replaces path in one step, with mode 0600.
func WriteFile(path string, b []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(b); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
