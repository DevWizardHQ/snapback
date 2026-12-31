// Package engine runs backups, prunes and restores for one server.
package engine

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// Version is set by release builds.
var Version = "2.0.0-dev"

// Waiting is the item of a step that lasts until another run has ended.
const Waiting = "waiting for another run to finish"

type Engine struct {
	Paths       paths.Paths
	Store       *config.Store
	Runner      runner.Runner
	Redactor    *runner.Redactor
	Now         func() time.Time
	OpenDB      func(dbdump.Conn) (dbdump.Driver, error)
	FreeSpace   func(context.Context, dbdump.Driver) int64
	OpenStorage func(config.Destination, config.S3Keys) (storage.Store, error)
	Progress    func(Step)
	Output      func(what, text string) // what the commands of a job print

	prune func(ctx context.Context, c config.Config, sec config.Secrets, l Location) (warning string, err error)
}

type Step struct {
	Phase, Item string
	Done, Total int64
}

func New(p paths.Paths) (*Engine, error) {
	red := runner.NewRedactor()
	run := runner.New(red)
	e := &Engine{
		Paths: p, Store: config.NewStore(p), Runner: run, Redactor: red, Now: time.Now,
		OpenDB:    func(c dbdump.Conn) (dbdump.Driver, error) { return dbdump.Open(c, run) },
		FreeSpace: dbdump.FreeSpace,
		OpenStorage: func(d config.Destination, k config.S3Keys) (storage.Store, error) {
			return storage.Open(d, k, run)
		},
	}
	e.prune = e.pruneSaved
	return e, nil
}

func (e *Engine) step(phase, item string) { e.progress(phase, item)(0, 0) }

func (e *Engine) progress(phase, item string) storage.Progress {
	return func(done, total int64) {
		if e.Progress != nil {
			e.Progress(Step{Phase: phase, Item: item, Done: done, Total: total})
		}
	}
}

func (e *Engine) load() (config.Config, config.Secrets, error) {
	c, sec, warnings, err := e.Store.Load()
	e.Redactor.Add(sec.All()...)
	for _, w := range warnings {
		e.step("warning", w)
	}
	return c, sec, err
}

func (e *Engine) loadJob(name string) (config.Config, config.Secrets, config.Job, error) {
	c, sec, err := e.load()
	if err != nil {
		return c, sec, config.Job{}, err
	}
	j, ok := c.Jobs[name]
	if !ok {
		return c, sec, j, fmt.Errorf("job %q does not exist; see: snapback job list", name)
	}
	if c.Server.Name == "" || c.Server.ID == "" {
		return c, sec, j, fmt.Errorf("this server has no name yet; run: snapback server init <name>")
	}
	return c, sec, j, nil
}

func (e *Engine) openDestination(c config.Config, sec config.Secrets, name string) (storage.Store, error) {
	d, ok := c.Destinations[name]
	if !ok {
		return nil, fmt.Errorf("destination %q does not exist", name)
	}
	return e.OpenStorage(d, sec.S3[name])
}

func (e *Engine) workDir(c config.Config) string {
	if c.WorkDir != "" {
		return c.WorkDir
	}
	return e.Paths.Work()
}

func sourceConn(sec config.Secrets, job string, s config.Source, tempDir string) dbdump.Conn {
	return dbdump.Conn{Type: s.Type, Host: s.Host, Port: s.Port, Socket: s.Socket, User: s.User,
		Password: sec.Databases[job+"/"+s.Name], TempDir: tempDir, Container: s.Container, Known: s.Databases}
}

func locker(j config.Job, sec config.Secrets, name string) (crypt.Locker, error) {
	if j.Encryption.Mode == "key" {
		return crypt.KeyLocker(j.Encryption.Recipient)
	}
	if len(sec.Passwords[name]) == 0 {
		return crypt.Locker{}, fmt.Errorf("job %s has no backup password", name)
	}
	return crypt.PasswordLocker(sec.Passwords[name][0])
}

// safeError keeps the error's identity but shows no secrets.
type safeError struct {
	text string
	err  error
}

func (s *safeError) Error() string { return s.text }
func (s *safeError) Unwrap() error { return s.err }

func (e *Engine) safe(err error) error {
	if err == nil {
		return nil
	}
	return &safeError{text: e.Redactor.String(err.Error()), err: err}
}

func SizeText(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f, i = f/1024, i+1
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}
