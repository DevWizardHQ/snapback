package engine

import (
	"context"
	"errors"
	"fmt"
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
)

var (
	ErrNeedKey = errors.New("this backup needs its password or private key")
	ErrExists  = errors.New("the database already exists")
)

type RestoreRequest struct {
	Location              Location
	ID, LocalFile         string
	Opener                *crypt.Opener
	Databases             []DBTarget
	Files                 []string
	Dir                   string
	InPlace               bool
	NoSafety, CreateRoles bool
}

type DBTarget struct {
	Source, Database, As string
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
		if t.As == "" {
			t.As = t.Database
		}
		if seen[t.As] {
			return fmt.Errorf("two databases would be restored as %q", t.As)
		}
		seen[t.As] = true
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
	var items []manifest.Item
	var entry Entry
	var p place
	file := r.LocalFile
	if file == "" {
		var err error
		if p, err = e.openLoaded(c, sec, r.Location); err != nil {
			return res, err
		}
		list, err := e.list(ctx, p)
		if err != nil {
			return res, err
		}
		if entry, err = list.find(r.ID); err != nil {
			return res, err
		}
		items = entry.Databases
	}
	open, err := e.restoreOpener(sec, r, entry)
	if err != nil {
		return res, err
	}
	var meta archive.Meta
	if file != "" {
		if meta, err = readMeta(file, open); err != nil {
			return res, err
		}
		for _, d := range meta.Databases {
			items = append(items, manifest.Item{Source: d.Source, Name: d.Name})
		}
	}
	targets, err := e.targets(ctx, c, sec, r, items, work)
	if err != nil {
		return res, err
	}
	if file == "" {
		if file, err = e.fetchEntry(ctx, p, entry, work); err != nil {
			return res, err
		}
		if meta, err = readMeta(file, open); err != nil {
			return res, err
		}
	}
	if err := e.extractDumps(ctx, file, open, targets, meta); err != nil {
		return res, err
	}
	if err := e.roles(ctx, targets, r.CreateRoles); err != nil {
		return res, err
	}

	var failed []error
	for _, t := range targets {
		d := DBResult{Target: t.DBTarget}
		if d.Err = ctx.Err(); d.Err == nil {
			e.restoreDatabase(ctx, t, r.NoSafety, work, &d)
		}
		if d.Err != nil {
			d.Err = e.safe(d.Err)
			failed = append(failed, fmt.Errorf("%s: %w", t.As, d.Err))
		}
		res.Databases = append(res.Databases, d)
	}
	if len(r.Files) > 0 && ctx.Err() == nil {
		if err := e.restoreFiles(ctx, file, open, r, &res); err != nil {
			failed = append(failed, fmt.Errorf("files: %w", err))
		}
	}
	return res, errors.Join(failed...)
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

func readMeta(file string, o crypt.Opener) (archive.Meta, error) {
	f, err := os.Open(file)
	if err != nil {
		return archive.Meta{}, err
	}
	defer f.Close()
	return archive.ReadMeta(f, o)
}

func readArchive(ctx context.Context, file string, o crypt.Opener, x archive.Extract) ([]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return archive.Read(ctx, f, o, x)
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
		if len(found) == 0 {
			return nil, fmt.Errorf("database %q is not in this backup", d.Database)
		}
		if len(found) > 1 {
			return nil, fmt.Errorf("database %q is in this backup more than once; name its source too", d.Database)
		}
		d.Source = found[0].Source
		need += found[0].Size
		t := &target{DBTarget: d, file: filepath.Join(work, "restore-"+strconv.Itoa(i)+".sql")}
		conn, err := e.targetConn(c, sec, r.Location.Job, d, work)
		if err != nil {
			return nil, err
		}
		t.kind = conn.Type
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
	for _, s := range c.Jobs[job].Sources {
		if s.Name == d.Source && !s.IsFiles() {
			return sourceConn(sec, job, s, work), nil
		}
	}
	return dbdump.Conn{}, fmt.Errorf("no database connection is saved for source %q; enter one", d.Source)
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
			return fmt.Errorf("%s: %w", t.As, ErrExists)
		}
		usable, err := t.driver.List(ctx)
		if err != nil {
			return err
		}
		if !slices.Contains(usable, t.As) {
			return fmt.Errorf("%s belongs to the database server and cannot be replaced", t.As)
		}
	}
	ok, err := t.driver.CanCreate(ctx, t.As)
	if err == nil && !ok {
		err = &NeedAdminError{Source: t.Source}
	}
	return err
}

func (e *Engine) extractDumps(ctx context.Context, file string, o crypt.Opener, targets []*target, meta archive.Meta) error {
	dumps := map[string]string{}
	for _, t := range targets {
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
	e.step("verify", filepath.Base(file))
	_, err := readArchive(ctx, file, o, archive.Extract{Dumps: dumps})
	return err
}

func (e *Engine) roles(ctx context.Context, targets []*target, create bool) error {
	var all []string
	for _, t := range targets {
		if family(t.meta.Type) != family(t.kind) {
			return fmt.Errorf("%s is a %s backup and cannot be loaded into %s", t.Database, t.meta.Type, t.kind)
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
		if err := t.driver.Drop(ctx, t.As); err != nil {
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
	return true, t.driver.Load(ctx, t.As, f)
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

func (e *Engine) restoreFiles(ctx context.Context, file string, o crypt.Opener, r RestoreRequest, res *RestoreResult) error {
	dir := r.Dir
	if r.InPlace {
		dir = "/"
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	e.step("files", dir)
	warnings, err := readArchive(ctx, file, o, archive.Extract{Files: r.Files, Dir: dir, Chown: e.Paths.Root})
	res.Warnings = append(res.Warnings, warnings...)
	if err == nil {
		res.Files = r.Files
	}
	return err
}
