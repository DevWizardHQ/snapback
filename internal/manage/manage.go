// Package manage has the rules for changing settings. The commands and the
// terminal UI share it; it neither prints nor asks.
package manage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/schedule"
	"github.com/DevWizardHQ/snapback/internal/storage"
	"github.com/DevWizardHQ/snapback/internal/update"
)

type Manager struct {
	Eng     *engine.Engine
	Log     *Log
	Updates *update.Client
	Binary  string // for the cron line
	Self    string // the file this program runs from
}

func New(eng *engine.Engine) (*Manager, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	self, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, err
	}
	m := &Manager{Eng: eng, Binary: cronName(binary), Self: self, Updates: update.New(), Log: &Log{path: filepath.Join(eng.Paths.LogDir, "snapback.log"), limit: 10 << 20}}
	eng.Output = func(what, text string) { m.Log.Write(what + " printed:\n" + text) }
	return m, nil
}

func (m *Manager) Settings() (config.Config, config.Secrets, []string, error) {
	c, s, warnings, err := m.Eng.Store.Load()
	m.Eng.Redactor.Add(s.All()...)
	return c, s, warnings, err
}

type scheduleError struct{ err error }

func (s *scheduleError) Error() string {
	return "the settings are saved, but the schedule is not active: " + s.err.Error()
}
func (s *scheduleError) Unwrap() error { return s.err }

// Saved tells whether the settings were written, although the schedule may have failed.
func Saved(err error) bool {
	var s *scheduleError
	return err == nil || errors.As(err, &s)
}

func (m *Manager) ApplySchedule(ctx context.Context) error {
	c, _, _, err := m.Settings()
	if err != nil {
		return err
	}
	if err := schedule.Install(ctx, m.Eng.Paths, c.Jobs, m.cronBinary(), m.Eng.Runner); err != nil {
		return &scheduleError{err}
	}
	return nil
}

func Sorted[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func put[V any](m *map[string]V, add map[string]V) {
	if *m == nil {
		*m = map[string]V{}
	}
	for k, v := range add {
		(*m)[k] = v
	}
}

var notName = regexp.MustCompile(`[^a-z0-9]+`)

// HostName is a server name made from this machine's.
func HostName() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	h = strings.Trim(notName.ReplaceAllString(h, "-"), "-")
	if !config.ValidName(h) {
		return "server"
	}
	return h
}

// SetServer changes the server's identity and returns the name of its backup folder.
func (m *Manager) SetServer(f func(*config.Config) error) (string, error) {
	var server config.Server
	err := m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error {
		err := f(c)
		server = c.Server
		return err
	})
	if err != nil {
		return "", err
	}
	return storage.ServerDir(server), nil
}

func missingJob(name string) error {
	return fmt.Errorf("job %q does not exist; see: snapback job list", name)
}
