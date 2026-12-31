package manage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/v1"
)

var ErrLocked = errors.New("this settings file needs its password")

// Bundle is an exported settings file.
type Bundle struct {
	config.Config
	Secrets *config.Secrets `toml:"secrets,omitempty"`
}

// Export saves the settings. With a password it includes the secrets and encrypts the file.
func (m *Manager) Export(file, password string) error {
	c, s, _, err := m.Settings()
	if err != nil {
		return err
	}
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("%s exists; choose another name", file)
	}
	out := Bundle{Config: c}
	if password != "" {
		out.Secrets = &s
	}
	text, err := toml.Marshal(out)
	if err != nil {
		return err
	}
	if password != "" {
		m.Eng.Redactor.Add(password)
		if text, err = encrypt(text, password); err != nil {
			return err
		}
	}
	return config.WriteFile(file, text)
}

func encrypt(text []byte, password string) ([]byte, error) {
	lock, err := crypt.PasswordLocker(password)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	w, err := lock.Wrap(&b)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(text); err != nil {
		return nil, err
	}
	err = w.Close()
	return b.Bytes(), err
}

func (m *Manager) ReadExport(file, password string) (*Bundle, error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(text, []byte("age-encryption.org/")) {
		if password == "" {
			return nil, ErrLocked
		}
		m.Eng.Redactor.Add(password)
		o, err := crypt.PasswordOpener(password)
		if err != nil {
			return nil, err
		}
		r, err := o.Open(bytes.NewReader(text))
		if err != nil {
			return nil, err
		}
		if text, err = io.ReadAll(r); err != nil {
			return nil, err
		}
	}
	var in Bundle
	if err := toml.NewDecoder(bytes.NewReader(text)).DisallowUnknownFields().Decode(&in); err != nil {
		return nil, fmt.Errorf("%s is not a Snapback settings file", file)
	}
	if in.Version > config.CurrentVersion {
		return nil, fmt.Errorf("%s was written by a newer Snapback", file)
	}
	return &in, in.Config.Validate()
}

func (m *Manager) Load(ctx context.Context, b *Bundle) error {
	err := m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		*c = b.Config
		c.Jobs = maps.Clone(b.Jobs)
		for name, j := range c.Jobs {
			if j.Enabled {
				j.Since = m.Eng.Now().UTC().Truncate(time.Second)
				c.Jobs[name] = j
			}
		}
		if b.Secrets != nil {
			s.Replace(*b.Secrets)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return m.ApplySchedule(ctx)
}

type V1 struct {
	Found    v1.Found
	Imported v1.Imported
	Taken    bool // imported earlier, but v1 is still in charge
}

// FindV1 returns nil when there is no v1 on this server. A file names settings in an unusual place.
func (m *Manager) FindV1(ctx context.Context, file string) (*V1, error) {
	c, _, _, err := m.Settings()
	if err != nil && !errors.Is(err, config.ErrNoConfig) {
		return nil, err
	}
	j, taken := c.Jobs[v1.JobName]
	if taken && (j.Enabled || j.V1Prefix == "") {
		return nil, fmt.Errorf("job %s exists already, so v1 was not imported", v1.JobName)
	}
	found, err := v1.Detect(ctx, m.Eng.Paths, m.Eng.Runner)
	if err != nil || found == nil && file == "" {
		return nil, err
	}
	if found == nil {
		found = &v1.Found{}
	}
	if file != "" {
		found.ConfigPath = file
	}
	out := &V1{Found: *found, Taken: taken}
	if taken {
		return out, nil
	}
	if out.Imported, err = v1.Import(ctx, found.ConfigPath, m.Eng.Runner); err != nil {
		return nil, err
	}
	m.Eng.Redactor.Add(out.Imported.Secrets.All()...)
	if found.Schedule != "" {
		if _, err := config.ParseSchedule(found.Schedule); err != nil {
			out.Imported.Warnings = append([]string{fmt.Sprintf("the v1 schedule %q was left out", found.Schedule)}, out.Imported.Warnings...)
		} else {
			out.Imported.Job.Schedule = found.Schedule
		}
	}
	return out, nil
}

// SaveV1 saves the imported job, disabled. The password is only used when v1 had none.
func (m *Manager) SaveV1(_ context.Context, in *V1, password string) error {
	v := in.Imported
	if !v.NeedsPassword {
		password = v.Secrets.Passwords[v1.JobName][0]
	}
	if password == "" {
		return errors.New("the backup password is empty")
	}
	m.Eng.Redactor.Add(password)
	v.Job.Encryption.Saved = true
	return m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		if c.Server.Name == "" {
			if err := engine.SetupIdentity(c, HostName()); err != nil {
				return err
			}
		}
		put(&c.Destinations, map[string]config.Destination{v1.DestinationName: v.Destination})
		put(&c.Jobs, map[string]config.Job{v1.JobName: v.Job})
		put(&s.Databases, v.Secrets.Databases)
		s.AddPassword(v1.JobName, password)
		put(&s.V1Zip, v.Secrets.V1Zip)
		put(&s.Webhooks, v.Secrets.Webhooks)
		if v.Channel.Name != "" {
			c.Notify = append(slices.DeleteFunc(c.Notify, func(o config.Channel) bool { return o.Name == v.Channel.Name }), v.Channel)
		}
		return nil
	})
}

// ActivateV1 lets the new job run instead of v1, and returns where the old settings are kept.
func (m *Manager) ActivateV1(ctx context.Context, f v1.Found) (string, error) {
	c, _, _, err := m.Settings()
	if err != nil {
		return "", err
	}
	j := c.Jobs[v1.JobName]
	if !j.Encryption.Saved {
		return "", fmt.Errorf("nobody has proved yet that the backup password is saved; make one with: snapback job edit %s --encryption password", v1.JobName)
	}
	if f.CronLine != "" && j.Schedule == "" {
		return "", fmt.Errorf("v1 runs on a schedule, but job %s has none; set it with: snapback job edit %s --schedule \"0 2 * * *\". v1 stays in charge", v1.JobName, v1.JobName)
	}
	enable := func(on bool) error {
		return m.changeJob(v1.JobName, func(j *config.Job) error { j.Enabled = on; return nil })
	}
	if err := enable(true); err != nil {
		return "", err
	}
	if err := m.ApplySchedule(ctx); err != nil {
		return "", errors.Join(err, enable(false), errors.New("v1 stays in charge"))
	}
	if err := v1.RemoveCronLine(ctx, f, m.Eng.Runner); err != nil {
		return "", fmt.Errorf("the new job is active, but the v1 line is still in the crontab; remove it with: crontab -e: %w", err)
	}
	old := f.ConfigPath + ".v1"
	if err := os.Chmod(f.ConfigPath, 0o600); err != nil {
		return "", err
	}
	return old, os.Rename(f.ConfigPath, old)
}
