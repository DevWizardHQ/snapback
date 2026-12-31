package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/runner"
)

const tempPrefix = ".snapback-"

var (
	programLimit int64 = 200 << 20
	stallTime          = time.Minute
	tryTime            = 10 * time.Second
)

var errStalled = errors.New("the server stopped sending; try again")

// body is an answer that is given up when nothing arrives for a while.
type body struct {
	io.ReadCloser
	total  int64
	timer  *time.Timer
	cancel context.CancelCauseFunc
	ctx    context.Context
}

func (b *body) Read(p []byte) (int, error) {
	b.timer.Reset(stallTime)
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF && b.ctx.Err() != nil {
		err = context.Cause(b.ctx)
	}
	return n, err
}

func (b *body) Close() error {
	b.timer.Stop()
	b.cancel(nil)
	return b.ReadCloser.Close()
}

func (c *Client) open(ctx context.Context, version, name string) (*body, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	b := &body{ctx: ctx, cancel: cancel, timer: time.AfterFunc(stallTime, func() { cancel(errStalled) })}
	res, err := c.get(ctx, c.Site+"/releases/download/v"+version+"/"+name)
	if err == nil {
		b.ReadCloser, b.total = res.Body, res.ContentLength
		if err = status(res); err == nil {
			return b, nil
		}
		_ = res.Body.Close()
	} else if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	b.timer.Stop()
	cancel(nil)
	return nil, err
}

func (c *Client) sum(ctx context.Context, version string) (string, error) {
	b, err := c.open(ctx, version, "checksums.txt")
	if err != nil {
		return "", err
	}
	defer b.Close()
	text, err := io.ReadAll(io.LimitReader(b, 64<<10))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(text), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == c.archive(version) {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("version %s has no checksum for %s", version, c.archive(version))
}

// Download leaves the checked program as a new file in dir and returns its path.
func (c *Client) Download(ctx context.Context, version, dir string, progress func(done, total int64)) (path string, err error) {
	defer func() {
		switch {
		case err != nil && ctx.Err() != nil:
			err = ctx.Err()
		case err != nil:
			err = fmt.Errorf("the download of version %s failed: %w", version, err)
		}
	}()
	removeOld(dir)
	out, err := os.CreateTemp(dir, tempPrefix)
	if err != nil {
		return "", needsRights(err)
	}
	defer func() {
		_ = out.Close()
		if err != nil {
			_ = os.Remove(out.Name())
		}
	}()
	want, err := c.sum(ctx, version)
	if err != nil {
		return "", err
	}
	in, err := c.open(ctx, version, c.archive(version))
	if err != nil {
		return "", err
	}
	defer in.Close()
	sum := sha256.New()
	count := &counter{total: in.total, report: progress}
	all := io.TeeReader(in, io.MultiWriter(sum, count))
	bad := unpack(all, out)
	if _, err := io.Copy(io.Discard, all); err != nil {
		return "", err
	}
	if hex.EncodeToString(sum.Sum(nil)) != want {
		return "", errors.New("the file is damaged: its SHA-256 is not the published one")
	}
	return out.Name(), errors.Join(bad, out.Chmod(0o755), out.Sync())
}

type counter struct {
	done, total int64
	report      func(done, total int64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.done += int64(len(p))
	if c.report != nil {
		c.report(c.done, c.total)
	}
	return len(p), nil
}

func unpack(in io.Reader, out io.Writer) error {
	z, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("the file is damaged: %w", err)
	}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		switch {
		case err == io.EOF:
			return errors.New("the file holds no program")
		case err != nil:
			return fmt.Errorf("the file is damaged: %w", err)
		case h.Name != "snapback" || h.Typeflag != tar.TypeReg:
			continue
		case h.Size > programLimit:
			return errors.New("the program is too large")
		}
		_, err = io.Copy(out, r)
		return err
	}
}

// removeOld removes what an earlier download left when it was killed.
func removeOld(dir string) {
	found, _ := filepath.Glob(filepath.Join(dir, tempPrefix+"*"))
	for _, f := range found {
		if st, err := os.Lstat(f); err == nil && st.Mode().IsRegular() && time.Since(st.ModTime()) > time.Hour {
			_ = os.Remove(f)
		}
	}
}

func needsRights(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("this user may not change the installed program; run it with sudo: %w", err)
	}
	return err
}

// Try runs the self-check of a new program: it starts, has this version and can read the present settings.
func Try(ctx context.Context, r runner.Runner, file, version string) error {
	got, err := ask(ctx, r, file)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && got.Version != version {
		err = errors.New("it is another version than expected")
	}
	if err != nil {
		return fmt.Errorf("version %s does not work on this server, so the installed version stays: %w", version, err)
	}
	return nil
}

// ask runs the self-check of a program, which prints "ok", its version and the newest settings format it reads.
func ask(ctx context.Context, r runner.Runner, file string) (Saved, error) {
	limited, cancel := context.WithTimeout(ctx, tryTime)
	defer cancel()
	var out strings.Builder
	err := r.Run(limited, runner.Cmd{Name: file, Args: []string{"self-check"}, Stdout: &out})
	if limited.Err() != nil {
		return Saved{}, errors.New("it did not answer")
	}
	if err != nil {
		return Saved{}, err
	}
	var s Saved
	if n, _ := fmt.Sscanf(out.String(), "ok %s %d\n", &s.Version, &s.Settings); n != 2 {
		return Saved{}, errors.New("it is not a Snapback that updates itself")
	}
	return s, nil
}
