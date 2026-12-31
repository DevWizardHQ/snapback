package archive

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/klauspost/compress/zstd"
)

var ctx = context.Background()

func keys(t *testing.T) (crypt.Locker, crypt.Opener) {
	t.Helper()
	private, public, err := crypt.GenerateKey()
	must(t, err)
	l, err := crypt.KeyLocker(public)
	must(t, err)
	o, err := crypt.KeyOpener(private)
	must(t, err)
	return l, o
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(text), mode))
	must(t, os.Chmod(path, mode))
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return d
}

func build(t *testing.T, l crypt.Locker, m Meta, fill func(*Writer)) (string, Sum) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.tar.zst.age")
	w, err := Create(path, l, m)
	must(t, err)
	fill(w)
	sum, err := w.Close()
	must(t, err)
	return path, sum
}

func extract(t *testing.T, path string, o crypt.Opener, e Extract) ([]string, error) {
	t.Helper()
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	return Read(ctx, f, o, e)
}

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return string(b)
}

func TestRoundTrip(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	when := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	write(t, src+"/tree/a b'ü.txt", "hello", 0o640)
	write(t, src+"/tree/sub/run.sh", "x", 0o755)
	must(t, os.Mkdir(src+"/tree/empty", 0o700))
	must(t, os.Symlink("sub/run.sh", src+"/tree/link"))
	must(t, os.Chtimes(src+"/tree/a b'ü.txt", when, when))
	write(t, src+"/dump", "CREATE TABLE x;", 0o600)
	meta := Meta{Databases: []DBMeta{{Source: "db", Name: "shop", Type: "postgresql", Owner: "bob", Roles: []string{"bob"}}}}

	path, sum := build(t, l, meta, func(w *Writer) {
		must(t, w.AddDump("db", "shop", src+"/dump"))
		r := w.AddPath(ctx, src+"/tree", Excluder{}, false)
		must(t, r.Err)
		if r.Bytes != 6 || r.Files != 2 || len(r.Warnings) != 0 {
			t.Errorf("got %+v", r)
		}
	})

	raw, err := os.ReadFile(path)
	must(t, err)
	s, m := sha256.Sum256(raw), md5.Sum(raw)
	if sum.Size != int64(len(raw)) || sum.SHA256 != hex.EncodeToString(s[:]) || sum.MD5 != hex.EncodeToString(m[:]) {
		t.Errorf("wrong sums %+v", sum)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Error("archive is not private")
	}
	if bytes.Contains(raw, []byte("hello")) {
		t.Error("archive is readable")
	}
	got, err := ReadMeta(bytes.NewReader(raw), o)
	must(t, err)
	if !reflect.DeepEqual(got, meta) {
		t.Errorf("got meta %+v", got)
	}

	out := realTemp(t)
	warnings, err := extract(t, path, o, Extract{Dumps: map[string]string{"db/shop": out + "/shop.sql"}, Files: []string{"/"}, Dir: out})
	must(t, err)
	if len(warnings) != 0 {
		t.Errorf("warnings %q", warnings)
	}
	if text(t, out+"/shop.sql") != "CREATE TABLE x;" {
		t.Error("wrong dump")
	}
	base := out + src + "/tree"
	if text(t, base+"/a b'ü.txt") != "hello" {
		t.Error("wrong file content")
	}
	st, err := os.Stat(base + "/a b'ü.txt")
	must(t, err)
	if st.Mode().Perm() != 0o640 || !st.ModTime().Equal(when) {
		t.Errorf("mode %o, time %v", st.Mode().Perm(), st.ModTime())
	}
	if st, err := os.Stat(base + "/empty"); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("empty folder: %v", err)
	}
	if target, _ := os.Readlink(base + "/link"); target != "sub/run.sh" {
		t.Errorf("link points to %q", target)
	}
}

func TestDatabaseNameEscaping(t *testing.T) {
	l, o := keys(t)
	dir := t.TempDir()
	names := []string{`My DB/"x"`, "a.b", "..", "ডাটা"}
	path, _ := build(t, l, Meta{}, func(w *Writer) {
		for _, n := range names {
			write(t, dir+"/d", "dump of "+n, 0o600)
			must(t, w.AddDump("db", n, dir+"/d"))
		}
	})
	for _, n := range names {
		_, err := extract(t, path, o, Extract{Dumps: map[string]string{"db/" + n: dir + "/out"}})
		must(t, err)
		if text(t, dir+"/out") != "dump of "+n {
			t.Errorf("%q came back wrong", n)
		}
	}
	if _, err := extract(t, path, o, Extract{Dumps: map[string]string{"db/none": dir + "/none"}}); err == nil {
		t.Error("a missing dump must be an error")
	}
}

func TestSelectiveFiles(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	write(t, src+"/shop/a", "1", 0o644)
	write(t, src+"/shop2/b", "2", 0o644)
	path, _ := build(t, l, Meta{}, func(w *Writer) { must(t, w.AddPath(ctx, src, Excluder{}, false).Err) })
	out := realTemp(t)
	_, err := extract(t, path, o, Extract{Files: []string{src + "/shop"}, Dir: out})
	must(t, err)
	if text(t, out+src+"/shop/a") != "1" {
		t.Error("wanted file is missing")
	}
	if _, err := os.Stat(out + src + "/shop2"); err == nil {
		t.Error("extracted an unwanted folder")
	}
	if _, err := extract(t, path, o, Extract{Files: []string{"/nope"}, Dir: out}); err == nil {
		t.Error("a missing path must be an error")
	}
}

func TestExcludedFilesAreLeftOut(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	write(t, src+"/keep", "1", 0o644)
	write(t, src+"/node_modules/x", "2", 0o644)
	ex, err := NewExcluder([]string{"node_modules"})
	must(t, err)
	path, _ := build(t, l, Meta{}, func(w *Writer) { must(t, w.AddPath(ctx, src, ex, false).Err) })
	out := realTemp(t)
	_, err = extract(t, path, o, Extract{Files: []string{"/"}, Dir: out})
	must(t, err)
	if _, err := os.Stat(out + src + "/node_modules"); err == nil {
		t.Error("excluded folder is in the archive")
	}
}

func TestFollowSymlinks(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	write(t, src+"/data/f", "1", 0o644)
	must(t, os.Mkdir(src+"/site", 0o755))
	must(t, os.Symlink(src+"/data", src+"/site/link"))
	must(t, os.Symlink(src+"/site", src+"/data/loop"))
	path, _ := build(t, l, Meta{}, func(w *Writer) {
		r := w.AddPath(ctx, src+"/site", Excluder{}, true)
		must(t, r.Err)
		if len(r.Warnings) == 0 {
			t.Error("a link loop needs a warning")
		}
	})
	out := realTemp(t)
	_, err := extract(t, path, o, Extract{Files: []string{"/"}, Dir: out})
	must(t, err)
	if text(t, out+src+"/site/link/f") != "1" {
		t.Error("link was not followed")
	}
}

func TestSelectedPathThatIsALink(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	write(t, src+"/releases/1/index", "1", 0o644)
	must(t, os.Symlink("releases/1", src+"/current"))
	path, _ := build(t, l, Meta{}, func(w *Writer) { must(t, w.AddPath(ctx, src+"/current", Excluder{}, false).Err) })
	out := realTemp(t)
	_, err := extract(t, path, o, Extract{Files: []string{"/"}, Dir: out})
	must(t, err)
	if text(t, out+src+"/current/index") != "1" {
		t.Error("the content behind the selected link is missing")
	}
}

func TestUnreadablePathIsError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	l, _ := keys(t)
	src := realTemp(t)
	must(t, os.MkdirAll(src+"/tree/locked", 0o755))
	must(t, os.Chmod(src+"/tree/locked", 0o000))
	defer os.Chmod(src+"/tree/locked", 0o700)
	write(t, src+"/tree2/secret", "x", 0o000)
	build(t, l, Meta{}, func(w *Writer) {
		for _, p := range []string{src + "/missing", src + "/tree", src + "/tree2"} {
			if w.AddPath(ctx, p, Excluder{}, false).Err == nil {
				t.Errorf("%s gave no error", p)
			}
		}
	})
}

func TestVanishingAndShrinkingFileWarns(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	write(t, src+"/a-gone", "1", 0o644)
	write(t, src+"/b-short", "1234567890", 0o644)
	write(t, src+"/c-last", "ok", 0o644)
	path, _ := build(t, l, Meta{}, func(w *Writer) {
		w.beforeOpen = func(p string) {
			switch filepath.Base(p) {
			case "a-gone":
				must(t, os.Remove(p))
			case "b-short":
				must(t, os.Truncate(p, 3))
			}
		}
		r := w.AddPath(ctx, src, Excluder{}, false)
		must(t, r.Err)
		if len(r.Warnings) != 2 {
			t.Errorf("warnings %q", r.Warnings)
		}
	})
	out := realTemp(t)
	_, err := extract(t, path, o, Extract{Files: []string{"/"}, Dir: out})
	must(t, err)
	if text(t, out+src+"/c-last") != "ok" {
		t.Error("archive is damaged")
	}
}

func TestSkipsSocketsAndFifosWithWarning(t *testing.T) {
	l, _ := keys(t)
	src := realTemp(t)
	must(t, syscall.Mkfifo(src+"/pipe", 0o600))
	build(t, l, Meta{}, func(w *Writer) {
		r := w.AddPath(ctx, src, Excluder{}, false)
		if r.Err != nil || len(r.Warnings) != 1 {
			t.Errorf("got %+v", r)
		}
	})
}

func handMade(t *testing.T, l crypt.Locker, headers []tar.Header) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "evil")
	f, err := os.Create(path)
	must(t, err)
	aw, err := l.Wrap(f)
	must(t, err)
	zw, err := zstd.NewWriter(aw)
	must(t, err)
	tw := tar.NewWriter(zw)
	for _, h := range headers {
		if h.Typeflag == tar.TypeReg {
			h.Size = 4
		}
		h.Mode = 0o777
		must(t, tw.WriteHeader(&h))
		if h.Typeflag == tar.TypeReg {
			_, err := io.WriteString(tw, "evil")
			must(t, err)
		}
	}
	must(t, tw.Close())
	must(t, zw.Close())
	must(t, aw.Close())
	must(t, f.Close())
	return path
}

func TestExtractRefusesEscape(t *testing.T) {
	l, o := keys(t)
	outside := realTemp(t)
	cases := map[string][]tar.Header{
		"dotdot":     {{Name: "files/../../x", Typeflag: tar.TypeReg}},
		"absolute":   {{Name: "/etc/x", Typeflag: tar.TypeReg}},
		"via link":   {{Name: "files/a", Typeflag: tar.TypeSymlink, Linkname: outside}, {Name: "files/a/x", Typeflag: tar.TypeReg}},
		"hard link":  {{Name: "files/a", Typeflag: tar.TypeLink, Linkname: "files/../../x"}},
		"device":     {{Name: "files/dev", Typeflag: tar.TypeChar}},
		"other root": {{Name: "extra/x", Typeflag: tar.TypeReg}},
	}
	for name, headers := range cases {
		t.Run(name, func(t *testing.T) {
			parent := realTemp(t)
			dir := parent + "/in"
			must(t, os.Mkdir(dir, 0o755))
			if _, err := extract(t, handMade(t, l, headers), o, Extract{Files: []string{"/"}, Dir: dir}); err == nil {
				t.Error("no error")
			}
			if e, _ := os.ReadDir(parent); len(e) != 1 {
				t.Error("wrote beside the target folder")
			}
			if e, _ := os.ReadDir(outside); len(e) != 0 {
				t.Error("wrote through a link")
			}
		})
	}
}

func TestExtractReplacesExistingFileAndKeepsOthers(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	write(t, src+"/f", "new", 0o644)
	path, _ := build(t, l, Meta{}, func(w *Writer) { must(t, w.AddPath(ctx, src, Excluder{}, false).Err) })
	out := realTemp(t)
	write(t, out+src+"/f", "old and longer", 0o444)
	write(t, out+src+"/extra", "stay", 0o644)
	_, err := extract(t, path, o, Extract{Files: []string{"/"}, Dir: out})
	must(t, err)
	if text(t, out+src+"/f") != "new" || text(t, out+src+"/extra") != "stay" {
		t.Error("wrong result")
	}
}

func TestTruncatedArchive(t *testing.T) {
	l, o := keys(t)
	src := realTemp(t)
	write(t, src+"/dump", strings.Repeat("x", 300_000), 0o600)
	path, sum := build(t, l, Meta{}, func(w *Writer) { must(t, w.AddDump("db", "a", src+"/dump")) })
	for _, size := range []int64{sum.Size - 1, sum.Size / 2, 10} {
		must(t, os.Truncate(path, size))
		if _, err := extract(t, path, o, Extract{Dumps: map[string]string{"db/a": src + "/out"}}); err == nil {
			t.Errorf("cut to %d bytes gave no error", size)
		}
	}
}

func TestCancelStopsReadingAndWriting(t *testing.T) {
	l, _ := keys(t)
	src := realTemp(t)
	write(t, src+"/f", "x", 0o644)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	build(t, l, Meta{}, func(w *Writer) {
		if w.AddPath(cancelled, src, Excluder{}, false).Err == nil {
			t.Error("AddPath ignored cancel")
		}
	})
}
