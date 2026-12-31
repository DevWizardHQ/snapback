// Package schedule runs jobs from cron.
package schedule

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
)

const (
	begin   = "# BEGIN SNAPBACK\n"
	end     = "# END SNAPBACK\n"
	managed = "# Written by snapback. Change it with: snapback job\n"
	grace   = time.Hour
)

var (
	cronFile = "/etc/cron.d/snapback"
	plain    = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
)

func Overdue(spec string, lastSuccess, now time.Time) bool {
	s, err := config.ParseSchedule(spec)
	return err == nil && now.After(s.Next(lastSuccess).Add(grace))
}

func Install(ctx context.Context, p paths.Paths, jobs map[string]config.Job, binary string, r runner.Runner) error {
	if usesFile(p) {
		return installFile(jobs, binary)
	}
	return installCrontab(ctx, jobs, binary, r)
}

// Alpine and macOS have no cron.d, only crontabs.
func usesFile(p paths.Paths) bool {
	st, err := os.Stat(filepath.Dir(cronFile))
	return p.Root && err == nil && st.IsDir()
}

// Matches tells whether Install would change nothing.
func Matches(ctx context.Context, p paths.Paths, jobs map[string]config.Job, binary string, r runner.Runner) (bool, error) {
	if usesFile(p) {
		now, err := os.ReadFile(cronFile)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return string(now) == fileText(jobs, binary), nil
	}
	now, err := ReadCrontab(ctx, r)
	if err != nil {
		return false, err
	}
	next, err := replaceBlock(now, entries(jobs, "", binary))
	return next == now, err
}

func entries(jobs map[string]config.Job, user, binary string) string {
	if !plain.MatchString(binary) {
		binary = "'" + strings.NewReplacer("'", `'\''`, "%", `\%`).Replace(binary) + "'"
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(jobs)) {
		if j := jobs[name]; j.Enabled && j.Schedule != "" {
			fmt.Fprintf(&b, "%s %s%s backup %s --scheduled\n", j.Schedule, user, binary, name)
		}
		// Without the private key a backup can only be tested while it is made.
		if j := jobs[name]; j.Enabled && j.Test.Schedule != "" && j.Encryption.Mode != "key" {
			fmt.Fprintf(&b, "%s %s%s restore-test %s --scheduled\n", j.Test.Schedule, user, binary, name)
		}
	}
	return b.String()
}

func fileText(jobs map[string]config.Job, binary string) string {
	list := entries(jobs, "root ", binary)
	if list == "" {
		return ""
	}
	return managed + "SHELL=/bin/sh\nPATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin\nHOME=/root\n" + list
}

func installFile(jobs map[string]config.Job, binary string) error {
	text := fileText(jobs, binary)
	if text == "" {
		if err := os.Remove(cronFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := config.WriteFile(cronFile, []byte(text)); err != nil {
		return err
	}
	return os.Chmod(cronFile, 0o644)
}

func installCrontab(ctx context.Context, jobs map[string]config.Job, binary string, r runner.Runner) error {
	list := entries(jobs, "", binary)
	if err := r.Look("crontab"); err != nil {
		if list == "" {
			return nil
		}
		return errors.New("crontab is not installed; install the cron package")
	}
	old, err := ReadCrontab(ctx, r)
	if err != nil {
		return err
	}
	next, err := replaceBlock(old, list)
	if err != nil || next == old {
		return err
	}
	return WriteCrontab(ctx, r, next)
}

func ReadCrontab(ctx context.Context, r runner.Runner) (string, error) {
	var out bytes.Buffer
	if err := r.Run(ctx, runner.Cmd{Name: "crontab", Args: []string{"-l"}, Stdout: &out}); err != nil {
		var exit *runner.ExitError
		if !errors.As(err, &exit) || !strings.Contains(exit.Stderr, "no crontab") {
			return "", fmt.Errorf("read the crontab: %w", err)
		}
	}
	return out.String(), nil
}

func WriteCrontab(ctx context.Context, r runner.Runner, text string) error {
	return r.Run(ctx, runner.Cmd{Name: "crontab", Args: []string{"-"}, Stdin: strings.NewReader(text)})
}

func replaceBlock(text, list string) (string, error) {
	block := ""
	if list != "" {
		block = begin + managed + list + end
	}
	from, to := strings.Index(text, begin), strings.Index(text, end)
	if from < 0 && to < 0 {
		if block != "" && text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		return text + block, nil
	}
	if from < 0 || to < from || strings.Count(text, begin) != 1 || strings.Count(text, end) != 1 {
		return "", errors.New("the SNAPBACK lines in the crontab are damaged; fix them with: crontab -e")
	}
	return text[:from] + block + text[to+len(end):], nil
}
