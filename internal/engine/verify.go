package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/DevWizardHQ/snapback/internal/state"
)

// Verify downloads a backup and compares its SHA-256 with the manifest.
func (e *Engine) Verify(ctx context.Context, l Location, id string) error {
	p, err := e.open(l)
	if err != nil {
		return err
	}
	work, done, err := e.lockedWork(ctx, p)
	if err != nil {
		return err
	}
	defer done()
	_, _, err = e.fetch(ctx, p, id, work)
	return e.safe(err)
}

// Download saves a checked, still encrypted backup in dir.
func (e *Engine) Download(ctx context.Context, l Location, id, dir string) (string, error) {
	p, err := e.open(l)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_, path, err := e.fetch(ctx, p, id, dir)
	return path, e.safe(err)
}

func (e *Engine) lockedWork(ctx context.Context, p place) (string, func(), error) {
	unlock, err := state.Lock(ctx, e.Paths, func() { e.step("check", "waiting for another run to finish") })
	if err != nil {
		return "", nil, err
	}
	work, cleanup, err := state.NewWork(e.workDir(p.config))
	if err != nil {
		unlock()
		return "", nil, fmt.Errorf("work folder: %w", err)
	}
	return work, func() { cleanup(); unlock() }, nil
}

func (e *Engine) fetch(ctx context.Context, p place, id, dir string) (Entry, string, error) {
	c, err := e.list(ctx, p)
	if err != nil {
		return Entry{}, "", err
	}
	entry, err := c.find(id)
	if err != nil {
		return entry, "", err
	}
	path, err := e.fetchEntry(ctx, p, entry, dir)
	return entry, path, err
}

func (e *Engine) fetchEntry(ctx context.Context, p place, entry Entry, dir string) (string, error) {
	if entry.Broken != "" {
		return "", fmt.Errorf("backup %s cannot be used: %s", entry.ID, entry.Broken)
	}
	if err := needSpace(dir, entry.Size, "the backup"); err != nil {
		return "", err
	}
	final := filepath.Join(dir, entry.Archive)
	part := final + ".part"
	defer os.Remove(part)
	e.step("download", entry.Archive)
	if err := p.store.Download(ctx, p.dir+"/"+entry.Archive, part, e.progress("download", entry.Archive)); err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	e.step("verify", entry.Archive)
	sum, err := sha256File(part)
	if err != nil {
		return "", err
	}
	if sum != entry.SHA256 {
		return "", errors.New("the backup in storage is damaged: its SHA-256 differs from the manifest")
	}
	return final, os.Rename(part, final)
}

func needSpace(dir string, need int64, what string) error {
	free, err := state.FreeBytes(dir)
	if err != nil {
		return err
	}
	if need > free {
		return fmt.Errorf("not enough disk space in %s: %s needs %s, only %s are free", dir, what, bytesText(need), bytesText(free))
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
