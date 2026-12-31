package archive

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/klauspost/compress/zstd"
)

type Extract struct {
	Dumps map[string]string
	Files []string
	Dir   string
	Chown bool
}

func ReadMeta(r io.Reader, o crypt.Opener) (Meta, error) {
	var m Meta
	tr, _, closeFn, err := openArchive(r, o)
	if err != nil {
		return m, err
	}
	defer closeFn()
	h, err := tr.Next()
	if err != nil {
		return m, damaged(err)
	}
	return m, readMeta(tr, h, &m)
}

func readMeta(tr *tar.Reader, h *tar.Header, m *Meta) error {
	if h.Name != metaName {
		return errors.New("this file is not a Snapback backup")
	}
	if err := json.NewDecoder(io.LimitReader(tr, 16<<20)).Decode(m); err != nil {
		return damaged(err)
	}
	return nil
}

func damaged(err error) error {
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("the backup is damaged or incomplete: %w", err)
}

// maxWindow is the limit of the zstd tool too.
const maxWindow = 128 << 20

func openArchive(r io.Reader, o crypt.Opener) (*tar.Reader, io.Reader, func(), error) {
	plain, err := o.Open(r)
	if err != nil {
		return nil, nil, nil, err
	}
	zr, err := zstd.NewReader(plain, zstd.WithDecoderMaxWindow(maxWindow), zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
	if err != nil {
		return nil, nil, nil, damaged(err)
	}
	return tar.NewReader(zr), zr, zr.Close, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Read always goes to the end, because only then is the whole archive proven intact.
func Read(ctx context.Context, r io.Reader, o crypt.Opener, e Extract) (warnings []string, err error) {
	tr, rest, closeFn, err := openArchive(contextReader{ctx, r}, o)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	x, err := newExtractor(e)
	if err != nil {
		return nil, err
	}
	defer x.close()
	for first := true; ; first = false {
		h, err := tr.Next()
		if err == io.EOF && !first {
			break
		}
		if err != nil {
			return x.warnings, damaged(err)
		}
		if first {
			var m Meta
			if h.Name == metaName {
				if err := readMeta(tr, h, &m); err != nil {
					return nil, err
				}
				continue
			}
		}
		if err := x.entry(h, tr); err != nil {
			return x.warnings, err
		}
	}
	if _, err := io.Copy(io.Discard, rest); err != nil {
		return x.warnings, damaged(err)
	}
	return x.warnings, x.finish()
}

// ReadTar restores files from a plain tar whose names have lost their leading slash.
func ReadTar(ctx context.Context, r io.Reader, e Extract) (warnings []string, err error) {
	x, err := newExtractor(e)
	if err != nil {
		return nil, err
	}
	defer x.close()
	tr := tar.NewReader(contextReader{ctx, r})
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return x.warnings, x.finish()
		}
		if err != nil {
			return x.warnings, damaged(err)
		}
		h.Name = filesRoot + strings.TrimLeft(strings.TrimPrefix(h.Name, "./"), "/")
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeSymlink, tar.TypeLink:
		default:
			x.warnings = append(x.warnings, h.Name+": special file left out")
			continue
		}
		if err := x.entry(h, tr); err != nil {
			return x.warnings, err
		}
	}
}

func newExtractor(e Extract) (*extractor, error) {
	x := &extractor{Extract: e, missing: map[string]bool{}}
	for k := range e.Dumps {
		x.missing["database "+k] = true
	}
	x.Files = nil
	for _, f := range e.Files {
		f = path.Clean(f)
		x.Files = append(x.Files, f)
		if f != "/" {
			x.missing[f] = true
		}
	}
	var err error
	if len(e.Files) > 0 {
		x.root, err = os.OpenRoot(e.Dir)
	}
	return x, err
}

func (x *extractor) close() {
	if x.root != nil {
		_ = x.root.Close()
	}
}

func (x *extractor) finish() error {
	if err := x.finishDirs(); err != nil {
		return err
	}
	for name := range x.missing {
		return fmt.Errorf("%s is not in this backup", name)
	}
	return nil
}

type extractor struct {
	Extract
	root     *os.Root
	missing  map[string]bool
	dirs     []*tar.Header
	warnings []string
}

func (x *extractor) entry(h *tar.Header, r io.Reader) error {
	if rest, ok := strings.CutPrefix(h.Name, dumpsRoot); ok && h.Typeflag == tar.TypeReg {
		return x.dump(rest, r)
	}
	rel, ok := strings.CutPrefix(h.Name, filesRoot)
	rel = strings.TrimSuffix(rel, "/")
	if rel == "" {
		rel = "."
	}
	if !ok || !filepath.IsLocal(rel) || path.Clean(rel) != rel {
		return fmt.Errorf("the backup contains an unsafe path %q", h.Name)
	}
	switch h.Typeflag {
	case tar.TypeReg, tar.TypeDir, tar.TypeSymlink, tar.TypeLink:
	default:
		return fmt.Errorf("the backup contains an unsupported entry %q", h.Name)
	}
	if !x.wanted("/" + rel) {
		return nil
	}
	if err := x.file(rel, h, r); err != nil {
		return fmt.Errorf("restore /%s: %w", rel, err)
	}
	return nil
}

func (x *extractor) dump(rest string, r io.Reader) error {
	source, name, _ := strings.Cut(rest, "/")
	name, err := url.PathUnescape(strings.TrimSuffix(name, ".sql"))
	if err != nil {
		return damaged(err)
	}
	key := source + "/" + name
	dest, ok := x.Dumps[key]
	if !ok {
		return nil
	}
	delete(x.missing, "database "+key)
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return copyAndClose(f, r)
}

func copyAndClose(f *os.File, r io.Reader) error {
	_, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func (x *extractor) wanted(p string) bool {
	found := false
	for _, want := range x.Files {
		if want == "/" || p == want || strings.HasPrefix(p, want+"/") {
			delete(x.missing, want)
			found = true
		}
	}
	return found
}

func (x *extractor) file(rel string, h *tar.Header, r io.Reader) error {
	if dir := path.Dir(rel); dir != "." {
		if err := x.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	switch h.Typeflag {
	case tar.TypeDir:
		if rel != "." {
			// Kept writable until every file inside is in place; finishDirs sets the real mode.
			if err := x.root.Mkdir(rel, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
		x.dirs = append(x.dirs, h)
		return nil
	case tar.TypeSymlink:
		if err := x.root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := x.root.Symlink(h.Linkname, rel); err != nil {
			return err
		}
		if x.Chown {
			return x.root.Lchown(rel, h.Uid, h.Gid)
		}
		return nil
	case tar.TypeLink:
		return x.hardLink(rel, h)
	}
	tmp := path.Join(path.Dir(rel), ".snapback-"+rand.Text())
	f, err := x.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = copyAndClose(f, r)
	if err == nil {
		err = x.attributes(tmp, h)
	}
	if err == nil {
		err = x.root.Rename(tmp, rel)
	}
	if err != nil {
		_ = x.root.Remove(tmp)
	}
	return err
}

func (x *extractor) hardLink(rel string, h *tar.Header) error {
	from := strings.TrimLeft(strings.TrimPrefix(h.Linkname, "./"), "/")
	if !x.wanted("/" + from) {
		if slices.Contains(x.Files, "/"+rel) {
			return fmt.Errorf("it is a hard link to /%s; restore that file too", from)
		}
		x.warnings = append(x.warnings, "/"+rel+": left out, because it is a hard link to /"+from)
		return nil
	}
	if err := x.root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return x.root.Link(from, rel)
}

func (x *extractor) attributes(name string, h *tar.Header) error {
	mode := h.FileInfo().Mode()
	if x.Chown {
		if err := x.root.Chown(name, h.Uid, h.Gid); err != nil {
			return err
		}
	} else {
		mode = mode.Perm()
	}
	if err := x.root.Chmod(name, mode&(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky)); err != nil {
		return err
	}
	return x.root.Chtimes(name, h.ModTime, h.ModTime)
}

func (x *extractor) finishDirs() error {
	for i := len(x.dirs) - 1; i >= 0; i-- {
		h := x.dirs[i]
		rel := strings.TrimSuffix(strings.TrimPrefix(h.Name, filesRoot), "/")
		if rel == "" {
			continue
		}
		if err := x.attributes(rel, h); err != nil {
			return fmt.Errorf("restore /%s: %w", rel, err)
		}
	}
	return nil
}
