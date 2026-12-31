// Package notify tells Slack, Discord and webhooks how a run ended.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

const (
	timeout      = 10 * time.Second
	discordLimit = 2000
)

type Event struct {
	Server, Job, Result, Message string
	Time                         time.Time
}

func Send(ctx context.Context, channels []config.Channel, urls map[string]string, e Event) error {
	var errs []error
	for _, c := range channels {
		if err := post(ctx, c.Type, urls[c.Name], e); err != nil {
			errs = append(errs, fmt.Errorf("notification %s: %w", c.Name, err))
		}
	}
	return errors.Join(errs...)
}

func payload(kind string, e Event) (map[string]string, error) {
	at := e.Time.Format("2006-01-02 15:04:05")
	text := fmt.Sprintf("[%s] Snapback on %s, job %s: %s (%s)", e.Result, e.Server, e.Job, e.Message, at)
	switch kind {
	case "slack":
		return map[string]string{"text": text}, nil
	case "discord":
		if r := []rune(text); len(r) > discordLimit {
			text = string(r[:discordLimit-1]) + "…"
		}
		return map[string]string{"content": text}, nil
	case "webhook":
		return map[string]string{"status": e.Result, "message": e.Message, "hostname": e.Server,
			"timestamp": at, "tool": "snapback", "job": e.Job}, nil
	}
	return nil, fmt.Errorf("unknown type %q", kind)
}

func post(ctx context.Context, kind, address string, e Event) error {
	if address == "" {
		return errors.New("no address is saved for it")
	}
	fields, err := payload(kind, e)
	if err != nil {
		return err
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New("the saved address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// url.Error prints the address, which holds the channel's token.
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("answered %s", resp.Status)
	}
	return nil
}
