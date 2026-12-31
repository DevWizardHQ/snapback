package manage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/notify"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// SaveDestination saves only what works.
func (m *Manager) SaveDestination(ctx context.Context, name string, d config.Destination, k config.S3Keys) error {
	m.Eng.Redactor.Add(k.SecretAccessKey)
	if err := (config.Config{Destinations: map[string]config.Destination{name: d}}).Validate(); err != nil {
		return err
	}
	var store storage.Store
	store, err := m.Eng.OpenStorage(d, k)
	if err == nil {
		err = store.Check(ctx)
	}
	if err != nil {
		return fmt.Errorf("the destination does not work and was not saved: %w", err)
	}
	return m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		put(&c.Destinations, map[string]config.Destination{name: d})
		delete(s.S3, name)
		if d.Type == "s3" {
			put(&s.S3, map[string]config.S3Keys{name: k})
		}
		return nil
	})
}

func (m *Manager) RemoveDestination(name string) error {
	return m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		if _, ok := c.Destinations[name]; !ok {
			return fmt.Errorf("destination %q does not exist", name)
		}
		for _, job := range Sorted(c.Jobs) {
			if slices.Contains(c.Jobs[job].Destinations, name) {
				return fmt.Errorf("destination %s is used by job %s", name, job)
			}
		}
		delete(c.Destinations, name)
		delete(s.S3, name)
		return nil
	})
}

// SaveChannel sends a test message, and saves the channel when it arrives.
func (m *Manager) SaveChannel(ctx context.Context, ch config.Channel, address string) error {
	m.Eng.Redactor.Add(address)
	if err := (config.Config{Notify: []config.Channel{ch}}).Validate(); err != nil {
		return err
	}
	cfg, _, _, err := m.Settings()
	if err != nil && !errors.Is(err, config.ErrNoConfig) {
		return err
	}
	test := notify.Event{Server: cfg.Server.Name, Job: "test", Result: "test", Message: "notifications work", Time: time.Now()}
	if err := notify.Send(ctx, []config.Channel{ch}, map[string]string{ch.Name: address}, test); err != nil {
		return fmt.Errorf("the test message failed, so nothing was saved: %w", err)
	}
	return m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		c.Notify = append(slices.DeleteFunc(c.Notify, func(o config.Channel) bool { return o.Name == ch.Name }), ch)
		put(&s.Webhooks, map[string]string{ch.Name: address})
		return nil
	})
}

func (m *Manager) RemoveChannel(name string) error {
	return m.Eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		n := len(c.Notify)
		c.Notify = slices.DeleteFunc(c.Notify, func(o config.Channel) bool { return o.Name == name })
		if len(c.Notify) == n {
			return fmt.Errorf("notification %q does not exist", name)
		}
		delete(s.Webhooks, name)
		return nil
	})
}
