package manage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
)

var ErrNotProven = errors.New("the password or key was not typed back")

type JobChange struct {
	Job            config.Job
	Base           *config.Job       // the job as it was read; nothing is saved when it has changed since
	DBPasswords    map[string]string // by source name; "" is "no password"
	BackupPassword string            // new one, or empty
	Unproven       bool              // the password or key was generated and not typed back yet
}

// SaveJob writes a new unproven job disabled, so that a secret that was shown is never lost.
// An existing job is not touched before the proof.
func (m *Manager) SaveJob(ctx context.Context, name string, ch JobChange, isNew bool) error {
	if ch.Unproven {
		if !isNew {
			return ErrNotProven
		}
		ch.Job.Enabled, ch.Job.Encryption.Saved = false, false
	}
	m.Eng.Redactor.Add(ch.BackupPassword)
	err := m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		old, exists := c.Jobs[name]
		switch {
		case isNew && exists:
			return fmt.Errorf("job %s exists; change it with: snapback job edit %s", name, name)
		case !isNew && !exists:
			return missingJob(name)
		case ch.Base != nil && !reflect.DeepEqual(old, *ch.Base):
			return ChangedElsewhere(name)
		}
		ch.Job.Since = m.since(old, ch.Job)
		put(&c.Jobs, map[string]config.Job{name: ch.Job})
		for source, password := range ch.DBPasswords {
			put(&s.Databases, map[string]string{name + "/" + source: password})
		}
		for key := range s.Databases {
			job, source, _ := strings.Cut(key, "/")
			if source == config.TestServer && ch.Job.Test.Server != nil {
				continue
			}
			if job == name && !slices.ContainsFunc(ch.Job.Sources, func(s config.Source) bool { return s.Name == source }) {
				delete(s.Databases, key)
			}
		}
		if ch.BackupPassword != "" {
			s.AddPassword(name, ch.BackupPassword)
		}
		return nil
	})
	if err != nil || ch.Unproven {
		return err
	}
	return m.ApplySchedule(ctx)
}

func ChangedElsewhere(name string) error {
	return fmt.Errorf("job %s was changed in another session, so nothing was saved; open it again", name)
}

func (m *Manager) changeJob(name string, f func(*config.Job) error) error {
	return m.Eng.Store.Update(func(c *config.Config, _ *config.Secrets) error {
		j, ok := c.Jobs[name]
		if !ok {
			return missingJob(name)
		}
		old := j
		if err := f(&j); err != nil {
			return err
		}
		j.Since = m.since(old, j)
		c.Jobs[name] = j
		return nil
	})
}

func (m *Manager) since(old, now config.Job) time.Time {
	if now.Enabled && (!old.Enabled || old.Schedule != now.Schedule || old.Test.Schedule != now.Test.Schedule) {
		return m.Eng.Now().UTC().Truncate(time.Second)
	}
	return old.Since
}

func WrongPassword(want, got string) string {
	if got == want {
		return ""
	}
	return "That is not the password."
}

func WrongKey(public, got string) string {
	switch {
	case crypt.Matches(got, public):
		return ""
	case strings.HasPrefix(got, "age1"):
		return "That is the public key. The private key starts with AGE-SECRET-KEY-."
	}
	return "That is not the private key of this job."
}

// Wrong returns the check for a job's proof.
func (m *Manager) Wrong(name string) (func(string) string, error) {
	c, sec, _, err := m.Settings()
	if err != nil {
		return nil, err
	}
	j, ok := c.Jobs[name]
	switch {
	case !ok:
		return nil, missingJob(name)
	case j.Encryption.Mode == "key":
		return func(got string) string { return WrongKey(j.Encryption.Recipient, got) }, nil
	case len(sec.Passwords[name]) == 0:
		return nil, fmt.Errorf("job %s has no backup password; set one with: snapback job edit %s --new-password", name, name)
	}
	return func(got string) string { return WrongPassword(sec.Passwords[name][0], got) }, nil
}

// EnableJob needs the password or private key as proof, unless it was given before.
func (m *Manager) EnableJob(ctx context.Context, name, proof string) error {
	c, _, _, err := m.Settings()
	if err != nil {
		return err
	}
	if !c.Jobs[name].Encryption.Saved {
		wrong, err := m.Wrong(name)
		if err != nil {
			return err
		}
		if proof == "" {
			return ErrNotProven
		}
		if problem := wrong(proof); problem != "" {
			return errors.New(problem)
		}
	}
	if err := m.changeJob(name, func(j *config.Job) error { j.Enabled, j.Encryption.Saved = true, true; return nil }); err != nil {
		return err
	}
	return m.ApplySchedule(ctx)
}

func (m *Manager) DisableJob(ctx context.Context, name string) error {
	if err := m.changeJob(name, func(j *config.Job) error { j.Enabled = false; return nil }); err != nil {
		return err
	}
	return m.ApplySchedule(ctx)
}

// RemoveJob keeps the backup password, because the backups stay in storage.
func (m *Manager) RemoveJob(ctx context.Context, name string) error {
	err := m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		if _, ok := c.Jobs[name]; !ok {
			return missingJob(name)
		}
		delete(c.Jobs, name)
		for key := range s.Databases {
			if strings.HasPrefix(key, name+"/") {
				delete(s.Databases, key)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return m.ApplySchedule(ctx)
}

// Databases connects to a server and lists what it holds.
func (m *Manager) Databases(ctx context.Context, conn dbdump.Conn) (names []string, err error) {
	m.Eng.Redactor.Add(conn.Password)
	defer func() {
		if err != nil {
			err = errors.New(m.Eng.Redactor.String(err.Error()))
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if conn.TempDir, err = os.MkdirTemp("", "snapback-test-"); err != nil {
		return nil, err
	}
	defer os.RemoveAll(conn.TempDir)
	d, err := m.Eng.OpenDB(conn)
	if err != nil {
		return nil, err
	}
	if err := d.Tools(); err != nil {
		return nil, err
	}
	if err := d.Ping(ctx); err != nil {
		return nil, err
	}
	return d.List(ctx)
}

func (m *Manager) HasDocker() bool { return m.Eng.Runner.Look(dbdump.Docker) == nil }

// Containers lists the running containers of databases. Their passwords are kept out of every message.
func (m *Manager) Containers(ctx context.Context) ([]dbdump.Container, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	all, err := dbdump.Containers(ctx, m.Eng.Runner)
	for _, c := range all {
		m.Eng.Redactor.Add(c.Password)
	}
	return all, err
}

// Unlock makes an opener from a private key or a password.
func Unlock(text string) (crypt.Opener, error) {
	if strings.Contains(text, "AGE-SECRET-KEY-") {
		return crypt.KeyOpener(text)
	}
	return crypt.PasswordOpener(text)
}
