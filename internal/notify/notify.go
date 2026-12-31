// Package notify tells people and other programs how a run ended.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

const (
	timeout      = 10 * time.Second
	discordLimit = 2000
	// Telegram counts UTF-16 units, of which a character has at most two.
	telegramLimit = 4096
)

type Event struct {
	Server, Job, Result, Message string
	Time                         time.Time
}

func Send(ctx context.Context, channels []config.Channel, urls map[string]string, e Event) error {
	errs := make([]error, len(channels))
	var all sync.WaitGroup
	for i, c := range channels {
		all.Go(func() {
			if err := send(ctx, c, urls[c.Name], e); err != nil {
				errs[i] = fmt.Errorf("notification %s: %w", c.Name, err)
			}
		})
	}
	all.Wait()
	return errors.Join(errs...)
}

// Telegram is the address of its API.
var Telegram = "https://api.telegram.org"

var botToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func send(ctx context.Context, c config.Channel, secret string, e Event) error {
	switch c.Type {
	case "email":
		return sendMail(ctx, c, secret, e)
	case "telegram":
		if !botToken.MatchString(secret) {
			return errors.New("the saved bot token is not valid")
		}
		return post(ctx, Telegram+"/bot"+secret+"/sendMessage", map[string]string{"chat_id": c.Chat, "text": cut(text(e), telegramLimit)})
	}
	if secret == "" {
		return errors.New("no address is saved for it")
	}
	fields, err := payload(c.Type, e)
	if err != nil {
		return err
	}
	return post(ctx, secret, fields)
}

func text(e Event) string {
	return fmt.Sprintf("[%s] Snapback on %s, job %s: %s (%s)", e.Result, e.Server, e.Job, e.Message, e.Time.Format("2006-01-02 15:04:05"))
}

func cut(s string, limit int) string {
	if units := utf16.Encode([]rune(s)); len(units) > limit {
		return strings.TrimSuffix(string(utf16.Decode(units[:limit-1])), "\uFFFD") + "…"
	}
	return s
}

func payload(kind string, e Event) (map[string]string, error) {
	switch kind {
	case "slack":
		return map[string]string{"text": text(e)}, nil
	case "discord":
		return map[string]string{"content": cut(text(e), discordLimit)}, nil
	case "webhook":
		return map[string]string{"status": e.Result, "message": e.Message, "hostname": e.Server,
			"timestamp": e.Time.Format("2006-01-02 15:04:05"), "tool": "snapback", "job": e.Job}, nil
	}
	return nil, fmt.Errorf("unknown type %q", kind)
}

func post(ctx context.Context, address string, fields map[string]string) error {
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
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var said struct{ Description string }
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&said) == nil && said.Description != "" {
			return fmt.Errorf("answered %s: %s", resp.Status, runner.Clean(said.Description))
		}
		return fmt.Errorf("answered %s", resp.Status)
	}
	return nil
}
