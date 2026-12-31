package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/storage"
	"github.com/DevWizardHQ/snapback/internal/v1"
)

var (
	ErrNeedKey = errors.New("this backup needs its password or private key")
	ErrNoSpace = errors.New("not enough disk space")
	ErrExists  = errors.New("the database already exists")
)

type RestoreRequest struct {
	Location              Location
	ID, LocalFile         string
	Opener                *crypt.Opener
	ZipPassword           string
	Databases             []DBTarget
	Files                 []string
	Dir                   string
	InPlace               bool
	NoSafety, CreateRoles bool
}

type DBTarget struct {
	Source, Database, As string
	Folder               string // write the dump into this folder instead of loading it
	Overwrite            bool
	Conn                 *dbdump.Conn
}

type RestoreResult struct {
	Databases []DBResult
	Files     []string
	Warnings  []string
}

type DBResult struct {
	Target      DBTarget
	Err         error
	File        string // what Folder got
	SafetyFile  string
	RolledBack  bool
	RollbackErr error
}

type NeedAdminError struct{ Source string }

func (n *NeedAdminError) Error() string {
	return fmt.Sprintf("the account of source %s may not create or replace databases; an admin account is needed", n.Source)
}

type MissingRolesError struct{ Roles []string }

func (m *MissingRolesError) Error() string {
	return "these database roles do not exist on the server: " + strings.Join(m.Roles, ", ")
}

type target struct {
	DBTarget
	driver  dbdump.Driver
	kind    string
	meta    archive.DBMeta
	file    string
	oldMeta archive.DBMeta
	oldDump string
}

func (r RestoreRequest) check() error {
	if len(r.Databases)+len(r.Files) == 0 {
		return errors.New("choose at least one database or file to restore")
	}
	if len(r.Files) > 0 && (r.Dir != "") == r.InPlace {
		return errors.New("choose a folder for the files, or their original place")
	}
	seen := map[string]bool{}
	for _, t := range r.Databases {
		if t.Folder != "" {
			continue
		}
		if t.As == "" {
			t.As = t.Database
		}
		name := t.As
		if t.Conn == nil && t.As == dbdump.RedisName {
			name = t.Source + "/" + t.As // every Redis has the same name
		}
		if seen[name] {
			return fmt.Errorf("two databases would be restored as %q", t.As)
		}
		seen[name] = true
	}
	return nil
}

func (e *Engine) Restore(ctx context.Context, r RestoreRequest) (RestoreResult, error) {
	if err := r.check(); err != nil {
		return RestoreResult{}, err
	}
	c, sec, err := e.load()
	if err != nil && (r.LocalFile == "" || !errors.Is(err, config.ErrNoConfig)) {
		return RestoreResult{}, err
	}
	work, done, err := e.lockedWork(ctx, place{config: c})
	if err != nil {
		return RestoreResult{}, err
	}
	defer done()
	e.expireSafety()
	result, err := e.restore(ctx, c, sec, r, work)
	return result, e.safe(err)
}

func (e *Engine) restore(ctx context.Context, c config.Config, sec config.Secrets, r RestoreRequest, work string) (RestoreResult, error) {
	var res RestoreResult
	b, err := e.locate(ctx, c, sec, r)
	if err != nil {
		return res, err
	}
	targets, err := e.targets(ctx, c, sec, r, b.items, work)
	if err != nil {
		return res, err
	}
	if b.file == "" {
		if b.file, err = b.fetch(work); err != nil {
			return res, err
		}
	}
	meta, err := b.meta()
	if err != nil {
		return res, err
	}
	if err := e.extractDumps(ctx, b, targets, meta); err != nil {
		return res, err
	}
	if err := e.roles(ctx, targets, r.CreateRoles); err != nil {
		return res, err
	}

	var failed []error
	for _, t := range targets {
		d := DBResult{Target: t.DBTarget}
		if d.Err = ctx.Err(); d.Err == nil && t.Folder != "" {
			d.File, d.Err = e.saveDump(t)
		} else if d.Err == nil {
			e.restoreDatabase(ctx, t, r.NoSafety, work, &d)
		}
		if d.Err != nil {
			d.Err = e.safe(d.Err)
			failed = append(failed, fmt.Errorf("%s: %w", runner.Clean(t.As), d.Err))
		}
		res.Databases = append(res.Databases, d)
	}
	if len(r.Files) > 0 && ctx.Err() == nil {
		if err := e.restoreFiles(ctx, b, r, &res); err != nil {
			failed = append(failed, fmt.Errorf("files: %w", err))
		}
	}
	return res, errors.Join(failed...)
}

// contents is one backup, from storage or a local file, new or v1.
type contents struct {
	file     string
	items    []manifest.Item
	fetch    func(dir string) (string, error)
	opener   crypt.Opener
	zip      bool
	password string
}

// Contents lists the databases in a local backup file. Files are chosen by path.
func (e *Engine) Contents(ctx context.Context, r RestoreRequest) ([]manifest.Item, error) {
	c, sec, err := e.load()
	if err != nil && !errors.Is(err, config.ErrNoConfig) {
		return nil, err
	}
	b, err := e.locate(ctx, c, sec, r)
	if err != nil {
		return nil, e.safe(err)
	}
	return b.items, nil
}

func isZip(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".zip") }

func (e *Engine) locate(ctx context.Context, c config.Config, sec config.Secrets, r RestoreRequest) (*contents, error) {
	b := &contents{file: r.LocalFile, zip: isZip(r.LocalFile + r.ID)}
	if b.zip {
		b.password = r.ZipPassword
		if b.password == "" {
			b.password = sec.V1Zip[r.Location.Job]
		}
		e.Redactor.Add(b.password)
	}
	var entry Entry
	if r.LocalFile == "" {
		p, err := e.openLoaded(c, sec, r.Location)
		if err != nil {
			return nil, err
		}
		list, err := e.list(ctx, p)
		if err != nil {
			others := slices.DeleteFunc(slices.Clone(c.Jobs[p.Job].Destinations), func(n string) bool { return n == p.Destination })
			if r.Location.Server == "" && len(others) > 0 {
				err = fmt.Errorf("%w; this job also keeps its backups in: %s", err, strings.Join(others, ", "))
			}
			return nil, err
		}
		if b.zip {
			i := slices.IndexFunc(list.V1, func(o storage.Object) bool { return o.Name == r.ID })
			if i < 0 {
				return nil, fmt.Errorf("v1 backup %q does not exist", r.ID)
			}
			b.fetch = func(dir string) (string, error) { return e.fetchV1(ctx, p, list.V1[i], dir) }
			return b, nil
		}
		if entry, err = list.find(r.ID); err != nil {
			return nil, err
		}
		b.items = entry.Databases
		b.fetch = func(dir string) (string, error) { return e.fetchEntry(ctx, p, entry, dir) }
	}
	if !b.zip {
		var err error
		if b.opener, err = e.restoreOpener(sec, r, entry); err != nil {
			return nil, err
		}
	}
	if b.file == "" {
		return b, nil
	}
	meta, err := b.meta()
	if err != nil {
		return nil, err
	}
	for _, d := range meta.Databases {
		b.items = append(b.items, manifest.Item{Source: d.Source, Name: d.Name, Type: d.Type})
	}
	return b, nil
}

func (e *Engine) fetchV1(ctx context.Context, p place, o storage.Object, dir string) (string, error) {
	if err := needSpace(dir, o.Size, "the backup"); err != nil {
		return "", err
	}
	path := filepath.Join(dir, o.Name)
	e.step("download", o.Name)
	if err := p.store.Download(ctx, o.Name, path, e.progress("download", o.Name)); err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	return path, nil
}

func (e *Engine) restoreOpener(sec config.Secrets, r RestoreRequest, entry Entry) (crypt.Opener, error) {
	switch {
	case r.Opener != nil:
		return *r.Opener, nil
	case r.LocalFile != "" && e.isSafetyFile(r.LocalFile) && sec.SafetyKey != "":
		return crypt.KeyOpener(sec.SafetyKey)
	case entry.Encryption != "key" && len(sec.Passwords[r.Location.Job]) > 0:
		return crypt.PasswordOpener(sec.Passwords[r.Location.Job]...)
	}
	return crypt.Opener{}, ErrNeedKey
}

func (b *contents) meta() (archive.Meta, error) {
	var m archive.Meta
	if b.zip {
		names, _, err := v1.List(b.file)
		for _, n := range names {
			m.Databases = append(m.Databases, archive.DBMeta{Name: n})
		}
		return m, err
	}
	f, err := os.Open(b.file)
	if err != nil {
		return m, err
	}
	defer f.Close()
	return archive.ReadMeta(f, b.opener)
}

func (b *contents) read(ctx context.Context, x archive.Extract) ([]string, error) {
	if b.zip {
		warnings, err := v1.ReadZip(ctx, b.file, b.password, x)
		if b.password == "" && errors.Is(err, v1.ErrPassword) {
			err = ErrNeedKey
		}
		return warnings, err
	}
	f, err := os.Open(b.file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return archive.Read(ctx, f, b.opener, x)
}

// targets connects to every server and refuses what cannot work, before anything is downloaded.
func (e *Engine) targets(ctx context.Context, c config.Config, sec config.Secrets, r RestoreRequest, items []manifest.Item, work string) ([]*target, error) {
	var out []*target
	var need int64
	for i, d := range r.Databases {
		if d.As == "" {
			d.As = d.Database
		}
		found := slices.DeleteFunc(slices.Clone(items), func(m manifest.Item) bool {
			return m.Name != d.Database || d.Source != "" && m.Source != d.Source
		})
		if len(found) == 0 && items == nil && isZip(r.ID) {
			// A v1 ZIP has no manifest; its contents are known only after the download.
			found = []manifest.Item{{Name: d.Database}}
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("database %q is not in this backup", d.Database)
		}
		if len(found) > 1 {
			return nil, fmt.Errorf("database %q is in this backup more than once; name its source too", d.Database)
		}
		d.Source = found[0].Source
		need += found[0].Size
		t := &target{DBTarget: d, file: filepath.Join(work, "restore-"+strconv.Itoa(i)+".sql")}
		if d.Folder != "" {
			out = append(out, t)
			continue
		}
		conn, err := e.targetConn(c, sec, r.Location.Job, d, work)
		if err != nil {
			return nil, err
		}
		t.kind = conn.Type
		conn.Known = append(slices.Clone(conn.Known), t.As)
		if t.driver, err = e.OpenDB(conn); err != nil {
			return nil, err
		}
		if err := e.checkTarget(ctx, t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, needSpace(work, need, "the restore")
}

func (e *Engine) targetConn(c config.Config, sec config.Secrets, job string, d DBTarget, work string) (dbdump.Conn, error) {
	if d.Conn != nil {
		conn := *d.Conn
		conn.TempDir = work
		e.Redactor.Add(conn.Password)
		return conn, nil
	}
	dbs := slices.DeleteFunc(slices.Clone(c.Jobs[job].Sources), func(s config.Source) bool {
		return s.IsFiles() || d.Source != "" && s.Name != d.Source
	})
	if len(dbs) == 1 {
		return sourceConn(sec, job, dbs[0], work), nil
	}
	return dbdump.Conn{}, fmt.Errorf("no database connection is saved for source %q; enter one", d.Source)
}

// Connection returns the saved connection of a job's source. An empty source is the only one.
func (e *Engine) Connection(job, source string) (dbdump.Conn, error) {
	c, sec, err := e.load()
	if err != nil {
		return dbdump.Conn{}, err
	}
	return e.targetConn(c, sec, job, DBTarget{Source: source}, "")
}

func (e *Engine) checkTarget(ctx context.Context, t *target) error {
	e.step("check", t.As)
	if err := t.driver.Tools(); err != nil {
		return err
	}
	if err := t.driver.Ping(ctx); err != nil {
		return err
	}
	exists, err := t.driver.Exists(ctx, t.As)
	if err != nil {
		return err
	}
	if exists {
		if !t.Overwrite {
			return fmt.Errorf("%s: %w", runner.Clean(t.As), ErrExists)
		}
		usable, err := t.driver.List(ctx)
		if err != nil {
			return err
		}
		if !slices.Contains(usable, t.As) {
			return fmt.Errorf("%s belongs to the database server and cannot be replaced", runner.Clean(t.As))
		}
	}
	ok, err := t.driver.CanCreate(ctx, t.As)
	if err == nil && !ok {
		err = &NeedAdminError{Source: t.Source}
	}
	return err
}

func (e *Engine) extractDumps(ctx context.Context, b *contents, targets []*target, meta archive.Meta) error {
	dumps := map[string]string{}
	for _, t := range targets {
		t.oldDump = t.file + ".old"
		key := t.Source + "/" + t.Database
		if first, ok := dumps[key]; ok {
			t.file = first
		}
		dumps[key] = t.file
		i := slices.IndexFunc(meta.Databases, func(m archive.DBMeta) bool { return m.Source == t.Source && m.Name == t.Database })
		if i < 0 {
			return fmt.Errorf("database %q is not in this backup", t.Database)
		}
		t.meta = meta.Databases[i]
	}
	e.step("verify", filepath.Base(b.file))
	_, err := b.read(ctx, archive.Extract{Dumps: dumps})
	return err
}

func (e *Engine) roles(ctx context.Context, targets []*target, create bool) error {
	var all []string
	targets = slices.DeleteFunc(slices.Clone(targets), func(t *target) bool { return t.Folder != "" })
	for _, t := range targets {
		if t.meta.Type != "" && family(t.meta.Type) != family(t.kind) {
			return fmt.Errorf("%s is a %s backup and cannot be loaded into %s", runner.Clean(t.Database), t.meta.Type, t.kind)
		}
		roles, err := t.driver.MissingRoles(ctx, t.meta)
		if err != nil {
			return err
		}
		all = append(all, roles...)
	}
	if len(all) == 0 {
		return nil
	}
	if !create {
		slices.Sort(all)
		return &MissingRolesError{Roles: slices.Compact(all)}
	}
	for _, t := range targets {
		// Asked again, because two databases may share a role.
		roles, err := t.driver.MissingRoles(ctx, t.meta)
		if err == nil && len(roles) > 0 {
			err = t.driver.CreateRoles(ctx, roles)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

var dumpExt = map[string]string{"mongodb": ".archive", "redis": ".rdb", "sqlite": ".db"}

// saveDump gives the person the dump itself, in a file of its own.
func (e *Engine) saveDump(t *target) (string, error) {
	if err := os.MkdirAll(t.Folder, 0o700); err != nil {
		return "", err
	}
	ext := dumpExt[t.meta.Type]
	if ext == "" {
		ext = ".sql"
	}
	base := strings.TrimSuffix(filepath.Base(t.Database), ext)
	if base == "." || base == ".." || base == "/" {
		base = "database"
	}
	e.step("files", t.Folder)
	in, err := os.Open(t.file)
	if err != nil {
		return "", err
	}
	defer in.Close()
	var out *os.File
	for n := 1; ; n++ {
		name := base + ext
		if n > 1 {
			name = base + "-" + strconv.Itoa(n) + ext
		}
		out, err = os.OpenFile(filepath.Join(t.Folder, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Close()); err != nil {
		_ = os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

func family(kind string) string {
	if kind == "mariadb" {
		return "mysql"
	}
	return kind
}

func (e *Engine) restoreDatabase(ctx context.Context, t *target, noSafety bool, work string, d *DBResult) {
	exists, err := t.driver.Exists(ctx, t.As)
	if err != nil {
		d.Err = err
		return
	}
	if exists {
		if !t.Overwrite {
			d.Err = ErrExists
			return
		}
		if !noSafety {
			if d.SafetyFile, d.Err = e.makeSafety(ctx, t, work); d.Err != nil {
				d.Err = fmt.Errorf("safety backup: %w", d.Err)
				return
			}
		}
		if d.Err = ctx.Err(); d.Err != nil {
			return
		}
		// The server may finish a drop whose client was stopped, so it must not be stopped.
		if err := t.driver.Drop(context.WithoutCancel(ctx), t.As); err != nil {
			d.Err = fmt.Errorf("remove the old database: %w%s", err, safetyNote(d.SafetyFile))
			if left, xerr := t.driver.Exists(context.WithoutCancel(ctx), t.As); xerr == nil && !left {
				e.rollBack(ctx, t, d)
			}
			return
		}
	}
	created, err := e.createAndLoad(ctx, t, t.meta, t.file)
	if err == nil {
		return
	}
	d.Err = err
	switch {
	case errors.Is(err, dbdump.ErrUntouched):
	case d.SafetyFile != "":
		e.rollBack(ctx, t, d)
	case created:
		if derr := t.driver.Drop(context.WithoutCancel(ctx), t.As); derr != nil {
			d.Err = fmt.Errorf("%w; the incomplete database could not be removed: %v", err, derr)
		}
	}
}

func (e *Engine) createAndLoad(ctx context.Context, t *target, meta archive.DBMeta, file string) (created bool, err error) {
	if err := t.driver.Create(ctx, t.As, meta); err != nil {
		return false, err
	}
	f, err := os.Open(file)
	if err != nil {
		return true, err
	}
	defer f.Close()
	e.step("load", t.As)
	if err := t.driver.Load(ctx, t.As, f); err != nil {
		return true, err
	}
	if err := t.driver.Settings(ctx, t.As, meta); err != nil {
		e.step("warning", fmt.Sprintf("%s is restored, but not all of its settings: %v", t.As, e.safe(err)))
	}
	return true, nil
}

// rollBack must finish even when the person pressed Ctrl-C.
func (e *Engine) rollBack(ctx context.Context, t *target, d *DBResult) {
	if d.SafetyFile == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	e.step("rollback", t.As)
	err := t.driver.Drop(ctx, t.As)
	if err == nil {
		_, err = e.createAndLoad(ctx, t, t.oldMeta, t.oldDump)
	}
	if err != nil {
		d.RollbackErr = e.safe(err)
		d.Err = fmt.Errorf("%w; putting the old data back also failed: %v%s", d.Err, d.RollbackErr, safetyNote(d.SafetyFile))
		return
	}
	d.RolledBack = true
	d.Err = fmt.Errorf("%w; the old data was put back", d.Err)
}

func safetyNote(file string) string {
	if file == "" {
		return ""
	}
	return "; the old data is safe in " + file
}

func (e *Engine) restoreFiles(ctx context.Context, b *contents, r RestoreRequest, res *RestoreResult) error {
	dir := r.Dir
	if r.InPlace {
		dir = "/"
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	e.step("files", dir)
	warnings, err := b.read(ctx, archive.Extract{Files: r.Files, Dir: dir, Chown: e.Paths.Root})
	res.Warnings = append(res.Warnings, warnings...)
	if err == nil {
		res.Files = r.Files
	}
	return err
}
