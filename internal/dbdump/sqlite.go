package dbdump

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"golang.org/x/sys/unix"
)

const sqliteHeader = "SQLite format 3\x00"

// sqlite has one database in each file, and the full path is its name.
type sqlite struct {
	conn Conn
	run  *tools
	was  map[string]fs.FileInfo // files that Drop removed
	real map[string]string      // where links led before that
}

func (s *sqlite) Tools() error {
	if s.run.Look("sqlite3") != nil {
		return errors.New("sqlite3 is not installed; install the sqlite3 package")
	}
	return nil
}

// file follows links, so that a link stays one when its target is replaced.
func (s *sqlite) file(db string) (string, error) {
	if !filepath.IsAbs(db) {
		return "", fmt.Errorf("%q is not the full path of a SQLite database", db)
	}
	if s.real[db] != "" {
		return s.real[db], nil
	}
	path, err := filepath.EvalSymlinks(db)
	if err != nil {
		return filepath.Clean(db), nil
	}
	if s.real == nil {
		s.real = map[string]string{}
	}
	s.real[db] = path
	return path, nil
}

// open checks that the file is a SQLite database, because sqlite3 would make a new one out of nothing.
func (s *sqlite) open(db string) (string, fs.FileInfo, error) {
	path, err := s.file(db)
	if err != nil {
		return "", nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	if !st.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s is not a file", db)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	if st.Size() == 0 {
		return path, st, nil // a new database without tables
	}
	head := make([]byte, len(sqliteHeader))
	if _, err := io.ReadFull(f, head); err != nil || string(head) != sqliteHeader {
		return "", nil, fmt.Errorf("%s is not a SQLite database; if it is a damaged one, move it away first", db)
	}
	return path, st, nil
}

func (s *sqlite) Ping(context.Context) error {
	for _, db := range s.conn.Known {
		if _, _, err := s.open(db); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *sqlite) List(context.Context) (out []string, _ error) {
	for _, db := range s.conn.Known {
		if _, _, err := s.open(db); err == nil {
			out = append(out, db)
		}
	}
	return out, nil
}

// Size counts the file twice, because the copy exists beside the dump for a moment.
func (s *sqlite) Size(_ context.Context, db string) (int64, error) {
	path, st, err := s.open(db)
	if err != nil {
		return 0, err
	}
	n := st.Size()
	if wal, err := os.Stat(path + "-wal"); err == nil {
		n += wal.Size()
	}
	return 2 * n, nil
}

func (s *sqlite) Inspect(_ context.Context, db string) (archive.DBMeta, error) {
	_, st, err := s.open(db)
	if err != nil {
		return archive.DBMeta{}, err
	}
	m := archive.DBMeta{Name: db, Type: "sqlite", Mode: uint32(st.Mode().Perm())}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		m.UID, m.GID = int(sys.Uid), int(sys.Gid)
	}
	return m, nil
}

func (s *sqlite) Dump(ctx context.Context, db string, w io.Writer) error {
	path, st, err := s.open(db)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.conn.TempDir, "sqlite-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	copied := filepath.Join(dir, "copy")
	quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(copied) + `"`
	var said bytes.Buffer
	// Without a read that stays open, .backup begins again after each write of another program.
	if err := s.run.Run(ctx, runner.Cmd{Name: "sqlite3", Args: []string{path, ".timeout 60000", "BEGIN; SELECT 1 FROM sqlite_master LIMIT 1;", ".backup " + quoted}, Stdout: &said}); err != nil {
		return err
	}
	if _, got, err := s.open(copied); err != nil || got.Size() == 0 && st.Size() > 0 {
		return fmt.Errorf("sqlite3 made no copy: %s", strings.TrimSpace(said.String()))
	}
	f, err := os.Open(copied)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func (s *sqlite) Exists(_ context.Context, db string) (bool, error) {
	_, _, err := s.open(db)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (s *sqlite) CanCreate(_ context.Context, db string) (bool, error) {
	path, err := s.file(db)
	if err != nil {
		return false, err
	}
	if err := unix.Access(filepath.Dir(path), unix.W_OK); err != nil {
		return false, fmt.Errorf("%s: %w", filepath.Dir(path), err)
	}
	return true, nil
}

func (s *sqlite) MissingRoles(context.Context, archive.DBMeta) ([]string, error) { return nil, nil }
func (s *sqlite) CreateRoles(context.Context, []string) error                    { return nil }

func (s *sqlite) Create(_ context.Context, db string, m archive.DBMeta) error {
	path, err := s.file(db)
	if err != nil {
		return err
	}
	mode, uid, gid := fs.FileMode(m.Mode).Perm(), m.UID, m.GID
	if st := s.was[path]; st != nil {
		mode = st.Mode().Perm()
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(sys.Uid), int(sys.Gid)
		}
	}
	if mode == 0 {
		mode = 0o600
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if os.Geteuid() == 0 {
		if err := f.Chown(uid, gid); err != nil {
			return err
		}
	}
	return f.Chmod(mode)
}

func (s *sqlite) Drop(_ context.Context, db string) error {
	path, err := s.file(db)
	if err != nil {
		return err
	}
	if st, err := os.Stat(path); err == nil {
		if s.was == nil {
			s.was = map[string]fs.FileInfo{}
		}
		s.was[path] = st
	}
	// The journals first: left alone, they would be applied to the restored file.
	for _, suffix := range []string{"-wal", "-shm", "-journal", ""} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *sqlite) Load(ctx context.Context, db string, r io.Reader) error {
	path, err := s.file(db)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return s.Check(ctx, db)
}

// Check reads the whole file and says what is damaged.
func (s *sqlite) Check(ctx context.Context, db string) error {
	path, _, err := s.open(db)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err := s.run.Run(ctx, runner.Cmd{Name: "sqlite3", Args: []string{path, "PRAGMA quick_check(1);"}, Stdout: &out}); err != nil {
		return err
	}
	if text := strings.TrimSpace(out.String()); text != "ok" {
		return fmt.Errorf("%s is damaged: %s", db, text)
	}
	return nil
}

func (s *sqlite) Settings(context.Context, string, archive.DBMeta) error { return nil }

func (s *sqlite) Tables(context.Context, string) ([]string, error) { return nil, nil }
