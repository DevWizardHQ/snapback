package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

const commandOutput = 16 << 10

var commandMinute = time.Minute

type commands struct {
	*Engine
	config.Commands
	server, job string
}

func (c *commands) before(ctx context.Context) error {
	if err := c.run(ctx, "before the backup", c.Before, "", ""); err != nil {
		return fmt.Errorf("the command before the backup: %w", err)
	}
	return nil
}

// after runs what follows a backup, also a cancelled one, and returns what went wrong.
func (c *commands) after(ctx context.Context, result, id string) (warnings []string) {
	ctx = context.WithoutCancel(ctx)
	what, command := "after a failed backup", c.Failure
	if result == manifest.Complete {
		what, command = "after a good backup", c.Success
	}
	for _, next := range [][2]string{{what, command}, {"after every backup", c.Always}} {
		if err := c.run(ctx, next[0], next[1], result, id); err != nil {
			warnings = append(warnings, fmt.Sprintf("the command %s: %v", next[0], err))
		}
	}
	return warnings
}

func (c *commands) run(ctx context.Context, what, command, result, id string) error {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	c.step("command", what)
	// A file, not a pipe: a program that the command leaves behind would keep a pipe open.
	out, err := os.CreateTemp("", "snapback-*.log")
	if err != nil {
		return err
	}
	defer func() { _ = out.Close(); _ = os.Remove(out.Name()) }()
	limit := time.Duration(c.Limit()) * commandMinute
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err = c.Runner.Run(limited, runner.Cmd{Name: "sh", Args: []string{"-c", "exec 2>&1\n" + command}, Stdout: out,
		Env: []string{"SNAPBACK_JOB=" + c.job, "SNAPBACK_SERVER=" + c.server, "SNAPBACK_RESULT=" + result, "SNAPBACK_ID=" + id}})
	c.show(what, out)
	var exit *runner.ExitError
	switch {
	case err == nil || ctx.Err() != nil:
		return errors.Join(err, ctx.Err())
	case limited.Err() != nil:
		return fmt.Errorf("it took longer than %d minute(s) and was stopped", c.Limit())
	case errors.As(err, &exit):
		return fmt.Errorf("it ended with code %d; what it printed is in the log", exit.Code)
	}
	return err
}

func (c *commands) show(what string, out *os.File) {
	size, err := out.Seek(0, io.SeekEnd)
	if err != nil || size == 0 || c.Output == nil {
		return
	}
	// More than is shown, so that a secret cut in two at the start is still found.
	from := max(0, size-2*commandOutput)
	b, _ := io.ReadAll(io.NewSectionReader(out, from, 2*commandOutput))
	text := c.Redactor.String(string(b))
	text = text[max(0, len(text)-commandOutput):]
	c.Output(c.job+": the command "+what, runner.CleanLines(strings.ToValidUTF8(text, "")))
}
