package testkit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
)

// GitHub serves releases whose program is a shell script.
type GitHub struct {
	Calls
	URL string
}

type Release struct{ Version, Notes, Program string }

// Program is a stand-in for a release of Snapback.
func Program(version string) string {
	return "#!/bin/sh\ncase $1 in self-check) echo ok " + version + " " + strconv.Itoa(config.CurrentVersion) + ";; version) echo snapback " + version + ";; esac\n"
}

func NewGitHub(t *testing.T, releases ...Release) *GitHub {
	t.Helper()
	g := &GitHub{}
	files, list := map[string][]byte{}, []map[string]any{}
	for _, r := range releases {
		if r.Program == "" {
			r.Program = Program(r.Version)
		}
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		Must(t, w.WriteHeader(&tar.Header{Name: "snapback", Mode: 0o755, Size: int64(len(r.Program))}))
		_, err := w.Write([]byte(r.Program))
		Must(t, err)
		Must(t, w.Close())
		Must(t, z.Close())
		name := fmt.Sprintf("snapback_%s_%s_%s.tar.gz", r.Version, runtime.GOOS, runtime.GOARCH)
		dir := "/releases/download/v" + r.Version + "/"
		files[dir+name] = b.Bytes()
		files[dir+"checksums.txt"] = fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(b.Bytes()), name)
		if latest := "/releases/latest/download/checksums.txt"; files[latest] == nil && !strings.Contains(r.Version, "-") {
			files[latest] = files[dir+"checksums.txt"]
		}
		list = append(list, map[string]any{"tag_name": "v" + r.Version, "body": r.Notes, "published_at": "2027-01-12T10:00:00Z",
			"assets": []any{map[string]any{"name": name}}})
	}
	var err error
	files["/releases"], err = json.Marshal(list)
	Must(t, err)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := g.add(r.Context(), strings.TrimPrefix(r.URL.Path, "/")); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	g.URL = s.URL
	return g
}

// Fail makes every request fail until Hook(nil).
func (g *GitHub) Fail(err error) { g.Hook(func(context.Context, string) error { return err }) }
