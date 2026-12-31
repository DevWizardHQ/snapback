// Package runner starts external programs without leaking secrets.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const stderrLimit = 64 << 10

type Cmd struct {
	Name   string
	Args   []string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type Runner interface {
	Run(ctx context.Context, c Cmd) error
	Look(name string) error
}

type ExitError struct {
	Name   string
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("%s failed with exit code %d", e.Name, e.Code)
	}
	return fmt.Sprintf("%s failed: %s", e.Name, e.Stderr)
}

type execRunner struct{ redact *Redactor }

func New(r *Redactor) Runner { return &execRunner{redact: r} }

func (x *execRunner) Look(name string) error {
	_, err := exec.LookPath(name)
	return err
}

func (x *execRunner) Run(ctx context.Context, c Cmd) error {
	var tail tailBuffer
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Stdin, c.Stdout, &tail
	if c.Stderr != nil {
		cmd.Stderr = io.MultiWriter(&tail, c.Stderr)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	done := make(chan struct{})
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		go func() {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			}
		}()
		return syscall.Kill(-pgid, syscall.SIGTERM)
	}
	cmd.WaitDelay = 3 * time.Second
	err := cmd.Run()
	close(done)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &ExitError{Name: c.Name, Code: ee.ExitCode(), Stderr: x.redact.String(strings.TrimSpace(string(tail)))}
	}
	return fmt.Errorf("run %s: %s", c.Name, x.redact.String(err.Error()))
}

type tailBuffer []byte

func (t *tailBuffer) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	if extra := len(*t) - stderrLimit; extra > 0 {
		*t = append((*t)[:0], (*t)[extra:]...)
	}
	return len(p), nil
}
