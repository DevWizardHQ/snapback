// Package paths knows where a root or user install keeps its files.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

type Paths struct {
	ConfigDir, StateDir, LogDir string
	Root                        bool
}

func Resolve(euid int, home string) Paths {
	if euid == 0 {
		return Paths{ConfigDir: "/etc/snapback", StateDir: "/var/lib/snapback", LogDir: "/var/log/snapback", Root: true}
	}
	base := filepath.Join(home, ".snapback")
	return Paths{ConfigDir: base, StateDir: filepath.Join(base, "state"), LogDir: filepath.Join(base, "logs")}
}

func (p Paths) Config() string  { return filepath.Join(p.ConfigDir, "config.toml") }
func (p Paths) Secrets() string { return filepath.Join(p.ConfigDir, "secrets.toml") }
func (p Paths) Work() string    { return filepath.Join(p.StateDir, "work") }
func (p Paths) Safety() string  { return filepath.Join(p.StateDir, "safety") }

// Previous holds the program and settings from before the last update.
func (p Paths) Previous() string { return filepath.Join(p.StateDir, "previous") }

func (p Paths) Ensure() error {
	for _, d := range []string{p.ConfigDir, p.StateDir, p.LogDir, p.Work(), p.Safety()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return fmt.Errorf("protect %s: %w", d, err)
		}
	}
	return nil
}
