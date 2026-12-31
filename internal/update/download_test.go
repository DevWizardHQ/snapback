package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/runner"
)

const archiveName = "snapback_2.0.1_linux_amd64.tar.gz"

func pack(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, h := range entries {
		text := h.PAXRecords["text"]
		h.PAXRecords, h.Mode = nil, 0o755
		if h.Size == 0 {
			h.Size = int64(len(text))
		}
		must(t, w.WriteHeader(&h))
		if h.Typeflag == tar.TypeReg {
			_, _ = io.Copy(w, io.LimitReader(io.MultiReader(strings.NewReader(text), zeros{}), h.Size))
		}
	}
	must(t, w.Close())
	must(t, z.Close())
	return b.Bytes()
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func file(name, text string) tar.Header {
	return tar.Header{Name: name, Typeflag: tar.TypeReg, PAXRecords: map[string]string{"text": text}}
}

// site serves one release. Without sums, the right ones are made.
func siteWith(t *testing.T, archive []byte, sums string) *Client {
	t.Helper()
	if sums == "" {
		sums = fmt.Sprintf("%x  other.tar.gz\n%x  %s\n", sha256.Sum256(nil), sha256.Sum256(archive), archiveName)
	}
	return client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/download/v2.0.1/checksums.txt":
			_, _ = io.WriteString(w, sums)
		case "/releases/download/v2.0.1/" + archiveName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	})
}

func isEmpty(t *testing.T, dir string) {
	t.Helper()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left %v", entries)
	}
}

func TestDownload(t *testing.T) {
	archive, dir := pack(t, file("README.md", "read"), file("snapback", "the program")), t.TempDir()
	var done, total int64
	got, err := siteWith(t, archive, "").Download(ctx, "2.0.1", dir, func(d, n int64) { done, total = d, n })
	must(t, err)
	b, err := os.ReadFile(got)
	must(t, err)
	st, _ := os.Stat(got)
	if string(b) != "the program" || st.Mode().Perm() != 0o755 || filepath.Dir(got) != dir {
		t.Errorf("got %q, %v, %s", b, st.Mode(), got)
	}
	if done != total || total != int64(len(archive)) {
		t.Errorf("progress ended at %d of %d", done, total)
	}
}

func TestDownloadLeavesNothing(t *testing.T) {
	good := pack(t, file("snapback", "the program"))
	for name, c := range map[string]struct {
		client *Client
		want   string
	}{
		"wrong sum":  {siteWith(t, good, fmt.Sprintf("%064x  %s\n", 1, archiveName)), "damaged"},
		"no line":    {siteWith(t, good, "abc  other\n"), "has no checksum"},
		"no program": {siteWith(t, pack(t, file("README.md", "x")), ""), "holds no program"},
		"a link":     {siteWith(t, pack(t, tar.Header{Name: "snapback", Typeflag: tar.TypeSymlink, Linkname: "/bin/sh"}), ""), "holds no program"},
		"a page":     {siteWith(t, []byte("<html>"), ""), "damaged"},
		"no release": {client(t, http.NotFound), "404"},
		"cut": {client(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "checksums.txt") {
				fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(good), archiveName)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(good)))
			_, _ = w.Write(good[:len(good)/2])
		}), "download"},
	} {
		dir := t.TempDir()
		if _, err := c.client.Download(ctx, "2.0.1", dir, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
		isEmpty(t, dir)
	}
}

func TestDownloadStops(t *testing.T) {
	old := stallTime
	stallTime = 100 * time.Millisecond
	defer func() { stallTime = old }()
	good := pack(t, file("snapback", "the program"))
	end := make(chan struct{})
	reached := make(chan struct{}, 2)
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "checksums.txt") {
			fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(good), archiveName)
			return
		}
		_, _ = w.Write(good[:10])
		w.(http.Flusher).Flush()
		reached <- struct{}{}
		<-end
	})
	defer close(end)
	dir := t.TempDir()
	if _, err := c.Download(ctx, "2.0.1", dir, nil); err == nil || !strings.Contains(err.Error(), "stopped sending") {
		t.Errorf("silent server: got %v", err)
	}
	isEmpty(t, dir)
	<-reached
	stallTime = time.Minute
	stop, cancel := context.WithCancel(ctx)
	go func() { <-reached; cancel() }()
	if _, err := c.Download(stop, "2.0.1", dir, nil); err != context.Canceled {
		t.Errorf("cancel: got %v", err)
	}
	isEmpty(t, dir)
}

func TestDownloadLimit(t *testing.T) {
	old := programLimit
	programLimit = 1 << 20
	defer func() { programLimit = old }()
	big := file("snapback", "")
	big.Size = 2 << 20
	dir := t.TempDir()
	if _, err := siteWith(t, pack(t, big), "").Download(ctx, "2.0.1", dir, nil); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("got %v", err)
	}
	isEmpty(t, dir)
}

func TestOldDownloadsAreRemoved(t *testing.T) {
	dir := t.TempDir()
	for name, age := range map[string]time.Duration{".snapback-old": 2 * time.Hour, ".snapback-now": 0, "other": 2 * time.Hour} {
		must(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
		at := time.Now().Add(-age)
		must(t, os.Chtimes(filepath.Join(dir, name), at, at))
	}
	_, err := siteWith(t, pack(t, file("snapback", "x")), "").Download(ctx, "2.0.1", dir, nil)
	must(t, err)
	entries, _ := os.ReadDir(dir)
	if _, err := os.Stat(filepath.Join(dir, ".snapback-old")); err == nil || len(entries) != 3 {
		t.Errorf("got %v", entries)
	}
}

func TestOnlyHTTPS(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("asked without https") }))
	defer plain.Close()
	s := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer s.Close()
	c := New()
	c.HTTP.Transport = s.Client().Transport
	c.Site = s.URL
	if _, err := c.Download(ctx, "2.0.1", t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "without https") {
		t.Errorf("got %v", err)
	}
}

func script(t *testing.T, dir, name, text string) string {
	t.Helper()
	f := filepath.Join(dir, name)
	must(t, os.WriteFile(f, []byte("#!/bin/sh\n"+text+"\n"), 0o755))
	return f
}

func TestTry(t *testing.T) {
	old := tryTime
	tryTime = 3 * time.Second
	defer func() { tryTime = old }()
	r := runner.New(runner.NewRedactor())
	dir := t.TempDir()
	must(t, Try(ctx, r, script(t, dir, "good", `[ "$1" = self-check ] && echo ok 2.0.1 1`), "2.0.1"))
	for name, text := range map[string]string{"fails": "echo unknown setting >&2; exit 1", "other": "echo ok 2.0.0 1", "hangs": "sleep 20"} {
		err := Try(ctx, r, script(t, dir, name, text), "2.0.1")
		if err == nil || !strings.Contains(err.Error(), "the installed version stays") {
			t.Errorf("%s: got %v", name, err)
		}
		if name == "fails" && !strings.Contains(err.Error(), "unknown setting") {
			t.Errorf("the reason is missing: %v", err)
		}
	}
}
