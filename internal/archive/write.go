// Package archive writes and reads backups: a tar, compressed with zstd and encrypted with age.
package archive

import (
	"archive/tar"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/klauspost/compress/zstd"
)

const (
	metaName  = "meta.json"
	dumpsRoot = "databases/"
	filesRoot = "files/"
)

type Meta struct {
	Databases []DBMeta `json:"databases,omitempty"`
}

type DBMeta struct {
	Source    string   `json:"source"`
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Charset   string   `json:"charset,omitempty"`
	Collation string   `json:"collation,omitempty"`
	Ctype     string   `json:"ctype,omitempty"`
	Owner     string   `json:"owner,omitempty"`
	Grants    []string `json:"grants,omitempty"`
	Roles     []string `json:"roles,omitempty"`
	// Mode, UID and GID belong to a SQLite file.
	Mode uint32 `json:"mode,omitempty"`
	UID  int    `json:"uid,omitempty"`
	GID  int    `json:"gid,omitempty"`
	// Settings holds [role or "", name, value] of ALTER DATABASE … SET, which a dump leaves out.
	Settings [][3]string `json:"settings,omitempty"`
	// Tables were there before and after the dump, so a restore test expects them.
	Tables []string `json:"tables,omitempty"`
}

// FileResult has Err set when something could not be read; the rest is still in the archive.
type FileResult struct {
	Path     string
	Bytes    int64
	Files    int64
	Warnings []string
	Err      error
}

type Sum struct {
	Size        int64
	SHA256, MD5 string
}

type Writer struct {
	file       *os.File
	size       int64
	sha, md    hash.Hash
	age        io.WriteCloser
	zstd       *zstd.Encoder
	tar        *tar.Writer
	err        error
	beforeOpen func(path string)
}

func Create(path string, l crypt.Locker, m Meta) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	w := &Writer{file: f, sha: sha256.New(), md: md5.New()}
	if err := w.start(l, m); err != nil {
		_ = f.Close()
		return nil, err
	}
	return w, nil
}

func (w *Writer) start(l crypt.Locker, m Meta) error {
	var err error
	if w.age, err = l.Wrap(io.MultiWriter(w.file, w.sha, w.md, (*counter)(&w.size))); err != nil {
		return err
	}
	if w.zstd, err = zstd.NewWriter(w.age, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<20), zstd.WithLowerEncoderMem(true)); err != nil {
		return err
	}
	w.tar = tar.NewWriter(w.zstd)
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := w.tar.WriteHeader(&tar.Header{Name: metaName, Mode: 0o600, Size: int64(len(b)), ModTime: time.Now()}); err != nil {
		return err
	}
	_, err = w.tar.Write(b)
	return err
}

type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}

func (w *Writer) fail(err error) error {
	if w.err == nil && err != nil {
		w.err = fmt.Errorf("write archive: %w", err)
	}
	return w.err
}

func (w *Writer) AddDump(source, database, dumpPath string) error {
	if w.err != nil {
		return w.err
	}
	f, err := os.Open(dumpPath)
	if err != nil {
		return w.fail(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return w.fail(err)
	}
	h := &tar.Header{Name: dumpsRoot + source + "/" + url.PathEscape(database) + ".sql", Mode: 0o600, Size: st.Size(), ModTime: st.ModTime()}
	if err := w.tar.WriteHeader(h); err != nil {
		return w.fail(err)
	}
	_, err = io.CopyN(w.tar, f, st.Size())
	return w.fail(err)
}

func (w *Writer) AddPath(ctx context.Context, path string, ex Excluder, follow bool) FileResult {
	path = filepath.Clean(path)
	a := &adder{w: w, ctx: ctx, ex: ex, follow: follow, res: FileResult{Path: path}}
	st, err := os.Stat(path)
	if err != nil {
		a.res.Err = err
		return a.res
	}
	a.add(path, st, nil)
	if w.err != nil {
		a.res.Err = w.err
	}
	return a.res
}

type adder struct {
	w      *Writer
	ctx    context.Context
	ex     Excluder
	follow bool
	res    FileResult
}

func (a *adder) problem(path string, err error) {
	if errors.Is(err, fs.ErrNotExist) && path != a.res.Path {
		a.warn(path, "disappeared while it was being read")
		return
	}
	if a.res.Err == nil {
		a.res.Err = err
	}
}

func (a *adder) warn(path, what string) {
	a.res.Warnings = append(a.res.Warnings, path+" "+what)
}

func (a *adder) add(path string, st fs.FileInfo, parents []fs.FileInfo) {
	if a.w.err != nil {
		return
	}
	if err := a.ctx.Err(); err != nil {
		a.res.Err = err
		return
	}
	switch {
	case st.IsDir():
		a.addDir(path, st, parents)
	case st.Mode().IsRegular():
		a.addFile(path, st)
	case st.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			a.problem(path, err)
			return
		}
		a.header(path, st, target)
	default:
		a.warn(path, "is not a regular file and was skipped")
	}
}

func (a *adder) header(path string, st fs.FileInfo, link string) bool {
	h, err := tar.FileInfoHeader(st, link)
	if err != nil {
		a.problem(path, err)
		return false
	}
	h.Name = filesRoot + path[1:]
	if st.IsDir() && path != "/" {
		h.Name += "/"
	}
	return a.w.fail(a.w.tar.WriteHeader(h)) == nil
}

func (a *adder) addDir(path string, st fs.FileInfo, parents []fs.FileInfo) {
	for _, p := range parents {
		if os.SameFile(p, st) {
			a.warn(path, "links back to a parent folder and was skipped")
			return
		}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		a.problem(path, err)
		return
	}
	if !a.header(path, st, "") {
		return
	}
	parents = append(parents[:len(parents):len(parents)], st)
	for _, e := range entries {
		child := filepath.Join(path, e.Name())
		if a.ex.Match(child) {
			continue
		}
		cst, err := os.Lstat(child)
		if err == nil && a.follow && cst.Mode()&fs.ModeSymlink != 0 {
			if target, terr := os.Stat(child); terr == nil {
				cst = target
			}
		}
		if err != nil {
			a.problem(child, err)
			continue
		}
		a.add(child, cst, parents)
	}
}

func (a *adder) addFile(path string, st fs.FileInfo) {
	if a.w.beforeOpen != nil {
		a.w.beforeOpen(path)
	}
	f, err := os.Open(path)
	if err != nil {
		a.problem(path, err)
		return
	}
	defer f.Close()
	if !a.header(path, st, "") {
		return
	}
	n, readErr, writeErr := copyFile(a.ctx, a.w.tar, f, st.Size())
	if writeErr != nil {
		_ = a.w.fail(writeErr)
		return
	}
	if n < st.Size() {
		if _, err := io.CopyN(a.w.tar, zeros{}, st.Size()-n); err != nil {
			_ = a.w.fail(err)
			return
		}
	}
	a.res.Files++
	a.res.Bytes += st.Size()
	if readErr != nil {
		a.problem(path, readErr)
		return
	}
	if after, err := f.Stat(); err != nil || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		a.warn(path, "changed while it was being read")
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// copyFile tells read problems, which spoil one file, from write problems, which spoil the archive.
func copyFile(ctx context.Context, w io.Writer, r io.Reader, size int64) (n int64, readErr, writeErr error) {
	buf := make([]byte, 128<<10)
	for n < size {
		if err := ctx.Err(); err != nil {
			return n, err, nil
		}
		got, err := r.Read(buf[:min(int64(len(buf)), size-n)])
		if got > 0 {
			if _, werr := w.Write(buf[:got]); werr != nil {
				return n, nil, werr
			}
			n += int64(got)
		}
		if err == io.EOF {
			return n, nil, nil
		}
		if err != nil {
			return n, err, nil
		}
	}
	return n, nil, nil
}

func (w *Writer) Close() (Sum, error) {
	_ = w.fail(w.tar.Close())
	_ = w.fail(w.zstd.Close())
	_ = w.fail(w.age.Close())
	_ = w.fail(w.file.Sync())
	_ = w.fail(w.file.Close())
	if w.err != nil {
		return Sum{}, w.err
	}
	return Sum{Size: w.size, SHA256: hex.EncodeToString(w.sha.Sum(nil)), MD5: hex.EncodeToString(w.md.Sum(nil))}, nil
}
