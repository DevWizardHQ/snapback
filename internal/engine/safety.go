package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/manifest"
)

const (
	safetyDays = 7
	timeFormat = "2006-01-02T150405Z"
)

var safetyName = regexp.MustCompile(`^safety_.+_(\d{4}-\d{2}-\d{2}T\d{6}Z)_[0-9a-f]{6}\.tar\.zst\.age$`)

// safetyKey makes the server's own key on first use.
func (e *Engine) safetyKey() (string, error) {
	var key string
	err := e.Store.Update(func(_ *config.Config, s *config.Secrets) error {
		if s.SafetyKey == "" {
			private, _, err := crypt.GenerateKey()
			if err != nil {
				return err
			}
			s.SafetyKey = private
		}
		key = s.SafetyKey
		return nil
	})
	e.Redactor.Add(key)
	return key, err
}

func (e *Engine) saveSafety(meta archive.DBMeta, source, dumpFile string) (string, error) {
	key, err := e.safetyKey()
	if err != nil {
		return "", err
	}
	public, err := crypt.Public(key)
	if err != nil {
		return "", err
	}
	lock, err := crypt.KeyLocker(public)
	if err != nil {
		return "", err
	}
	id := make([]byte, 3)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	// A SQLite database is named by its path, which may be longer than a file name can be.
	label := url.PathEscape(meta.Name)
	if len(label) > 100 {
		label = url.PathEscape(filepath.Base(meta.Name))
	}
	name := "safety_" + label[max(0, len(label)-100):] + "_" + e.Now().UTC().Format(timeFormat) + "_" + hex.EncodeToString(id) + manifest.ArchiveExt
	path := filepath.Join(e.Paths.Safety(), name)
	meta.Source = source
	w, err := archive.Create(path, lock, archive.Meta{Databases: []archive.DBMeta{meta}})
	if err != nil {
		return "", err
	}
	err = w.AddDump(source, meta.Name, dumpFile)
	if _, cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func (e *Engine) expireSafety() {
	entries, _ := os.ReadDir(e.Paths.Safety())
	for _, f := range entries {
		m := safetyName.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		if at, err := time.Parse(timeFormat, m[1]); err == nil && e.Now().Sub(at) > safetyDays*24*time.Hour {
			_ = os.Remove(filepath.Join(e.Paths.Safety(), f.Name()))
		}
	}
}

func (e *Engine) isSafetyFile(path string) bool {
	abs, err := filepath.Abs(path)
	return err == nil && filepath.Dir(abs) == e.Paths.Safety()
}

// makeSafety copies a live database before it is replaced. The plain dump stays
// in the work folder for a rollback.
func (e *Engine) makeSafety(ctx context.Context, t *target, work string) (string, error) {
	size, err := t.driver.Size(ctx, t.As)
	if err != nil {
		return "", err
	}
	for _, dir := range []string{work, e.Paths.Safety()} {
		if err := needSpace(dir, size, "the safety backup"); err != nil {
			return "", err
		}
	}
	e.step("dump", t.As)
	if t.oldMeta, err = t.driver.Inspect(ctx, t.As); err != nil {
		return "", err
	}
	t.oldMeta.Name = t.As
	if err := dumpFile(ctx, dump{driver: t.driver, name: t.As, file: t.oldDump}); err != nil {
		return "", err
	}
	return e.saveSafety(t.oldMeta, t.Source, t.oldDump)
}
