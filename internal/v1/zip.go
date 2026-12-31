package v1

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/yeka/zip"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/crypt"
)

const filesTar = "Files/files.tar"

var ErrPassword = crypt.ErrWrongKey

func database(f *zip.File) (string, bool) {
	name, ok := strings.CutPrefix(f.Name, "Databases/")
	name, sql := strings.CutSuffix(name, ".sql")
	return name, ok && sql && name != ""
}

// List needs no password, because a ZIP does not hide its file names.
func List(zipPath string) (databases []string, files bool, err error) {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, false, fmt.Errorf("the v1 backup is damaged: %w", err)
	}
	defer z.Close()
	for _, f := range z.File {
		if name, ok := database(f); ok {
			databases = append(databases, name)
		}
		files = files || f.Name == filesTar
	}
	return databases, files, nil
}

// ReadZip extracts from a v1 backup. Dumps are keyed "/<database>", as v1 had no sources.
func ReadZip(ctx context.Context, zipPath, password string, e archive.Extract) (warnings []string, err error) {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("the v1 backup is damaged: %w", err)
	}
	defer z.Close()
	for _, f := range z.File {
		if f.IsEncrypted() {
			f.SetPassword(password)
		}
		if err := prove(ctx, f); err != nil {
			return nil, err
		}
	}
	missing := map[string]bool{}
	for key := range e.Dumps {
		missing[key] = true
	}
	foundFiles := len(e.Files) == 0
	for _, f := range z.File {
		if name, ok := database(f); ok && e.Dumps["/"+name] != "" {
			if err := save(ctx, f, e.Dumps["/"+name]); err != nil {
				return nil, err
			}
			delete(missing, "/"+name)
		}
		if f.Name == filesTar && !foundFiles {
			foundFiles = true
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			warnings, err = archive.ReadTar(ctx, r, archive.Extract{Files: e.Files, Dir: e.Dir, Chown: e.Chown})
			_ = r.Close()
			if err != nil {
				return warnings, err
			}
		}
	}
	for key := range missing {
		return warnings, fmt.Errorf("database %s is not in this backup", strings.TrimPrefix(key, "/"))
	}
	if !foundFiles {
		return warnings, errors.New("this backup has no files")
	}
	return warnings, nil
}

type contextWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c contextWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}

// prove reads an entry to its end, where the checksum is compared.
func prove(ctx context.Context, f *zip.File) error {
	r, err := f.Open()
	if err == nil {
		_, err = io.Copy(contextWriter{ctx, io.Discard}, r)
		_ = r.Close()
	}
	switch {
	case err == nil || ctx.Err() != nil:
		return ctx.Err()
	case f.IsEncrypted():
		return fmt.Errorf("%w, or it is damaged", ErrPassword)
	}
	return fmt.Errorf("the v1 backup is damaged: %s: %w", f.Name, err)
}

func save(ctx context.Context, f *zip.File, path string) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(contextWriter{ctx, out}, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
