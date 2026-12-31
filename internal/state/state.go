// Package state holds the run lock, work folders and the history of runs.
package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/paths"
)

const workPrefix = "snapback-run-"

var historyLimit = 1000

type Run struct {
	Job      string             `json:"job"`
	ID       string             `json:"id,omitempty"`
	Result   string             `json:"result"`
	Error    string             `json:"error,omitempty"`
	Started  time.Time          `json:"started"`
	Finished time.Time          `json:"finished"`
	Size     int64              `json:"size,omitempty"`
	Missing  []manifest.Failure `json:"missing,omitempty"`
	// FailedCopies has the reason for each destination that did not get its copy.
	FailedCopies map[string]string `json:"failed_copies,omitempty"`
}

// Running tells whether a backup, prune or restore holds the lock.
func Running(p paths.Paths) bool {
	f, err := os.Open(filepath.Join(p.StateDir, "lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB), unix.EWOULDBLOCK)
}

func Lock(ctx context.Context, p paths.Paths, waiting func()) (func(), error) {
	if err := p.Ensure(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(p.StateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for first := true; ; first = false {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			_ = f.Close()
			return nil, err
		}
		if first && waiting != nil {
			waiting()
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func NewWork(dir string) (string, func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, err
	}
	for _, e := range entries {
		if ok, _ := filepath.Match(workPrefix+"*", e.Name()); ok && e.IsDir() {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return "", nil, err
			}
		}
	}
	path, err := os.MkdirTemp(dir, workPrefix)
	if err != nil {
		return "", nil, err
	}
	return path, func() { _ = os.RemoveAll(path) }, nil
}

func historyFile(p paths.Paths) string { return filepath.Join(p.StateDir, "history.jsonl") }

func history(p paths.Paths) ([]Run, error) {
	b, err := os.ReadFile(historyFile(p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []Run
	for line := range bytes.Lines(b) {
		var r Run
		if json.Unmarshal(line, &r) == nil {
			runs = append(runs, r)
		}
	}
	return runs, nil
}

func Record(p paths.Paths, r Run) error {
	runs, err := history(p)
	if err != nil {
		return err
	}
	runs = trim(append(runs, r))
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range runs {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return config.WriteFile(historyFile(p), b.Bytes())
}

// trim keeps the newest runs, and of every job at least the last one and the last complete one.
func trim(runs []Run) []Run {
	var kept []Run
	last, good := map[string]bool{}, map[string]bool{}
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		complete := r.Result == manifest.Complete
		if len(runs)-i <= historyLimit || !last[r.Job] || complete && !good[r.Job] {
			kept = append(kept, r)
		}
		last[r.Job] = true
		good[r.Job] = good[r.Job] || complete
	}
	slices.Reverse(kept)
	return kept
}

// Last returns the newest runs first; an empty job means every job.
func Last(p paths.Paths, job string, n int) ([]Run, error) {
	runs, err := history(p)
	var out []Run
	for i := len(runs) - 1; i >= 0 && len(out) < n; i-- {
		if job == "" || runs[i].Job == job {
			out = append(out, runs[i])
		}
	}
	return out, err
}

func FreeBytes(path string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
