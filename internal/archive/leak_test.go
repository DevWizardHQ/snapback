package archive

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/crypt"
)

func TestNoGoroutineLeaks(t *testing.T) {
	private, public, err := crypt.GenerateKey()
	must(t, err)
	lock, err := crypt.KeyLocker(public)
	must(t, err)
	open, err := crypt.KeyOpener(private)
	must(t, err)
	src := t.TempDir()
	must(t, os.WriteFile(filepath.Join(src, "a"), make([]byte, 1<<20), 0o600))
	cycle := func() {
		file := filepath.Join(t.TempDir(), "x")
		w, err := Create(file, lock, Meta{})
		must(t, err)
		w.AddPath(context.Background(), src, Excluder{}, false)
		_, err = w.Close()
		must(t, err)
		b, err := os.ReadFile(file)
		must(t, err)
		_, err = Read(context.Background(), bytes.NewReader(b), open, Extract{})
		must(t, err)
		if _, err = Read(context.Background(), bytes.NewReader(b[:len(b)/2]), open, Extract{}); err == nil {
			t.Fatal("a cut archive was read")
		}
	}
	cycle()
	before := runtime.NumGoroutine()
	for range 30 {
		cycle()
	}
	for i := 0; runtime.NumGoroutine() > before && i < 50; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines before, %d after", before, after)
	}
}
