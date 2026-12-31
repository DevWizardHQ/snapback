package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/notify"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

const cleanupTime = 30 * time.Second

// NotSelected is why a part is missing that the person left out of this run.
const NotSelected = "not selected for this run"

const checkTime = time.Minute

var ErrPartial = errors.New("the backup is partial")

type BackupOptions struct {
	Scheduled bool
	Only      string
}

type Check struct {
	Name string
	Err  error
}

func (e *Engine) Backup(ctx context.Context, job string, o BackupOptions) (manifest.Manifest, error) {
	if err := e.runnable(job, o); err != nil {
		return manifest.Manifest{}, err
	}
	unlock, err := state.Lock(ctx, e.Paths, func() { e.step("check", Waiting) })
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer unlock()
	c, sec, j, err := e.loadJob(job)
	if err != nil {
		return manifest.Manifest{}, err
	}

	e.expireSafety()
	run := state.Run{Job: job, Started: e.Now()}
	around := &commands{Engine: e, Commands: j.Commands, server: c.Server.Name, job: job}
	var m manifest.Manifest
	var skipped int
	var failed map[string]string
	held := heldBackup{clean: func() {}}
	defer func() { held.clean() }()
	if err = around.before(ctx); err == nil {
		m, skipped, failed, err = e.backup(ctx, c, sec, job, o, &held)
	}
	err = e.safe(err)
	switch {
	case err != nil:
	case len(m.Missing) > skipped:
		err = &safeError{text: "the backup is partial; missing: " + failures(m.Missing), err: ErrPartial}
	case len(failed) > 0:
		err = &safeError{text: "the backup is good, but not every copy; " + CopyFailures(failed), err: ErrCopy}
	}
	run.FailedCopies = failed
	run.Finished, run.ID, run.Size, run.Missing, run.Result = e.Now(), m.ID, m.Size, m.Missing, m.Result
	if err != nil {
		run.Error = err.Error()
		if !errors.Is(err, ErrPartial) && !errors.Is(err, ErrCopy) {
			run.Result = "failed"
		}
	}
	recordErr := state.Record(e.Paths, run)
	warnings := around.after(ctx, run.Result, run.ID)

	// A cancelled run must still tell people that it failed.
	after, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTime)
	defer cancel()
	if len(failed) > 0 {
		e.notify(after, c, sec, job, "copy failed", CopyFailures(failed))
	}
	switch {
	case errors.Is(err, ErrCopy):
	case err != nil:
		e.notify(after, c, sec, job, run.Result, run.Error)
	case j.NotifySuccess:
		e.notify(after, c, sec, job, run.Result, fmt.Sprintf("backup %s, %s", m.ID, SizeText(m.Size)))
	}
	if len(warnings) > 0 {
		e.notify(after, c, sec, job, "warning", strings.Join(warnings, "; "))
	}
	if recordErr != nil {
		e.notify(after, c, sec, job, "warning", "could not write the history: "+recordErr.Error())
	}
	if (err == nil || errors.Is(err, ErrCopy)) && m.Result == manifest.Complete {
		if warning := e.pruneAfter(ctx, c, sec, job, failed); warning != "" {
			after, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTime)
			defer cancel()
			e.notify(after, c, sec, job, "warning", warning)
		}
	}
	if len(held.dumps) > 0 && ctx.Err() == nil {
		t := state.Test{ID: m.ID, Started: e.Now()}
		if _, terr := e.finishTest(ctx, c, sec, job, t, e.tryDumps(ctx, c, sec, job, held.work, held.dumps)); terr != nil {
			e.step("warning", "the backup is good, but its restore test failed: "+terr.Error())
		}
	}
	return m, err
}

func (e *Engine) runnable(job string, o BackupOptions) error {
	_, _, j, err := e.loadJob(job)
	if err != nil {
		return err
	}
	if !j.Enabled {
		return fmt.Errorf("job %s is disabled; enable it with: snapback job enable %s", job, job)
	}
	if !slices.Contains([]string{"", "db", "files"}, o.Only) {
		return fmt.Errorf("only %q: use \"db\" or \"files\"", o.Only)
	}
	if !slices.ContainsFunc(j.Sources, func(s config.Source) bool { return wanted(s, o.Only) }) {
		return fmt.Errorf("job %s has no source of type %q", job, o.Only)
	}
	return nil
}

func wanted(s config.Source, only string) bool {
	return only == "" || s.IsFiles() == (only == "files")
}

func failures(list []manifest.Failure) string {
	var out []string
	for _, f := range list {
		out = append(out, fmt.Sprintf("%s/%s (%s)", f.Source, f.Name, f.Reason))
	}
	return strings.Join(out, "; ")
}

func (e *Engine) notify(ctx context.Context, c config.Config, sec config.Secrets, job, result, message string) {
	err := notify.Send(ctx, c.Notify, sec.Webhooks, notify.Event{
		Server: c.Server.Name, Job: job, Result: result, Message: e.Redactor.String(message), Time: e.Now()})
	if err != nil {
		e.step("warning", e.Redactor.String(err.Error()))
	}
	if result == "warning" {
		e.step("warning", e.Redactor.String(message))
	}
}

func (e *Engine) pruneAfter(ctx context.Context, c config.Config, sec config.Secrets, job string, failed map[string]string) string {
	if e.IdentityChanged(c) {
		return "this machine is not the one Snapback was set up on, so nothing was pruned; see: snapback server"
	}
	e.step("prune", "")
	var warnings []string
	for i, name := range c.Jobs[job].Destinations {
		if failed[name] != "" {
			continue
		}
		warning, err := e.prune(ctx, c, sec, Location{Destination: name, Job: job})
		if err != nil {
			warning = "the backup is good, but old backups were not pruned: " + err.Error()
		}
		if warning != "" && i > 0 {
			warning = name + ": " + warning
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return strings.Join(warnings, "; ")
}

type dump struct {
	source config.Source
	driver dbdump.Driver
	name   string
	file   string
}

type backupRun struct {
	*Engine
	work    string
	sec     config.Secrets
	m       manifest.Manifest
	md5     string
	exclude []string
	need    int64 // what the backup takes at most
	keep    bool  // the dumps stay in the work folder for a restore test
}

func (b *backupRun) miss(source, name string, err error) {
	b.m.Missing = append(b.m.Missing, manifest.Failure{Source: source, Name: name, Reason: b.Redactor.String(err.Error())})
}

func (e *Engine) backup(ctx context.Context, c config.Config, sec config.Secrets, job string, o BackupOptions, held *heldBackup) (_ manifest.Manifest, skipped int, failed map[string]string, _ error) {
	j := c.Jobs[job]
	started := e.Now()
	b := &backupRun{Engine: e, sec: sec, m: manifest.Manifest{
		Format: manifest.Format, Snapback: Version, ID: manifest.NewID(job, started), Job: job, Started: started.UTC(),
		ServerName: c.Server.Name, ServerID: c.Server.ID, Encryption: j.Encryption.Mode,
	}}
	b.m.Archive = b.m.ID + manifest.ArchiveExt
	fail := func(err error) (manifest.Manifest, int, map[string]string, error) {
		return manifest.Manifest{ID: b.m.ID, Missing: b.m.Missing}, 0, nil, err
	}

	dir, err := filepath.Abs(e.workDir(c))
	if err != nil {
		return fail(err)
	}
	b.exclude = []string{dir}
	work, cleanup, err := state.NewWork(dir)
	if err != nil {
		return fail(fmt.Errorf("work folder: %w", err))
	}
	held.clean, held.work, b.work = cleanup, work, work

	lock, err := locker(j, sec, job)
	if err != nil {
		return fail(err)
	}
	e.step("check", "storage")
	store, err := e.openDestination(c, sec, j.Destinations[0])
	if err != nil {
		return fail(err)
	}
	if err := store.Check(ctx); err != nil {
		return fail(fmt.Errorf("storage: %w", err))
	}

	var dumps []dump
	var files []config.Source
	for _, s := range j.Sources {
		switch {
		case !wanted(s, o.Only):
			b.miss(s.Name, "all", errors.New(NotSelected))
			skipped++
		case s.IsFiles():
			files = append(files, s)
		default:
			dumps = append(dumps, b.databases(ctx, job, s)...)
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if err := b.disk(ctx, dumps, files); err != nil {
		return fail(err)
	}
	dumps, meta, err := b.dump(ctx, dumps)
	if err != nil {
		return fail(err)
	}
	b.keep = b.testDue(j, job) && len(dumps) > 0 && b.roomToKeep(ctx, c, job, dumps)
	if err := b.archive(ctx, lock, dumps, meta, files); err != nil {
		return fail(err)
	}
	if len(b.m.Databases)+len(b.m.Files) == 0 {
		return fail(errors.New("nothing could be backed up: " + failures(b.m.Missing)))
	}
	b.m.Result = manifest.Complete
	if len(b.m.Missing) > 0 {
		b.m.Result = manifest.Partial
	}
	if err := b.upload(ctx, store, storage.Dir(c.Server, job)+"/"); err != nil {
		return fail(err)
	}
	failed = b.copies(ctx, c, job)
	if b.keep {
		for i, d := range dumps {
			held.dumps = append(held.dumps, testDump{meta: meta.Databases[i], file: d.file})
		}
	}
	return b.m, skipped, failed, nil
}

func (b *backupRun) databases(ctx context.Context, job string, s config.Source) []dump {
	b.step("check", s.Name)
	names := s.Databases
	drv, err := b.OpenDB(sourceConn(b.sec, job, s, b.work))
	if err == nil {
		err = drv.Tools()
	}
	if err == nil {
		err = drv.Ping(ctx)
	}
	if err == nil && s.All {
		names, err = drv.List(ctx)
		names = slices.DeleteFunc(names, func(n string) bool { return strings.HasPrefix(n, TestPrefix) })
		if err == nil && len(names) == 0 {
			err = errors.New("no databases found")
		}
	}
	if err != nil {
		if s.All {
			names = []string{"all databases"}
		}
		for _, n := range names {
			b.miss(s.Name, n, err)
		}
		return nil
	}
	var out []dump
	for _, n := range names {
		out = append(out, dump{source: s, driver: drv, name: n})
	}
	return out
}

func (b *backupRun) disk(ctx context.Context, dumps []dump, files []config.Source) error {
	var need int64
	for _, d := range dumps {
		// Without a size the dump itself still reports what is wrong.
		n, _ := d.driver.Size(ctx, d.name)
		need += n
	}
	for _, s := range files {
		ex, err := archive.NewExcluder(append(slices.Clone(s.Exclude), b.exclude...))
		if err != nil {
			return fmt.Errorf("source %s: %w", s.Name, err)
		}
		for _, p := range s.Paths {
			need += treeSize(ctx, p, ex)
		}
	}
	b.need = need
	if err := needSpace(filepath.Dir(b.work), need, "the backup"); err != nil {
		return err
	}
	return ctx.Err()
}

func treeSize(ctx context.Context, path string, ex archive.Excluder) (total int64) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0
	}
	_ = filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if ex.Match(path + strings.TrimPrefix(p, real)) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func (b *backupRun) dump(ctx context.Context, all []dump) ([]dump, archive.Meta, error) {
	var good []dump
	var meta archive.Meta
	room := tableBytes
	for i, d := range all {
		b.progress("dump", d.name)(int64(i), int64(len(all)))
		d.file = filepath.Join(b.work, strconv.Itoa(i)+".sql")
		m, err := d.driver.Inspect(ctx, d.name)
		var tables []string
		if err == nil {
			tables = tablesOf(ctx, d, room)
			err = dumpFile(ctx, d)
		}
		if ctx.Err() != nil {
			return nil, meta, ctx.Err()
		}
		if err != nil {
			_ = os.Remove(d.file)
			b.miss(d.source.Name, d.name, err)
			continue
		}
		if len(tables) > 0 {
			still := tablesOf(ctx, d, room)
			m.Tables = slices.DeleteFunc(tables, func(t string) bool { return !slices.Contains(still, t) })
			for _, t := range m.Tables {
				room -= len(t)
			}
		}
		m.Source, m.Name = d.source.Name, d.name
		meta.Databases = append(meta.Databases, m)
		good = append(good, d)
	}
	return good, meta, nil
}

func dumpFile(ctx context.Context, d dump) error {
	f, err := os.OpenFile(d.file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = d.driver.Dump(ctx, d.name, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && fileSize(d.file) == 0 {
		err = errors.New("the dump is empty")
	}
	return err
}

func (b *backupRun) archive(ctx context.Context, lock crypt.Locker, dumps []dump, meta archive.Meta, files []config.Source) error {
	w, err := archive.Create(filepath.Join(b.work, b.m.Archive), lock, meta)
	if err != nil {
		return err
	}
	add := func() error {
		for _, d := range dumps {
			b.step("archive", d.name)
			size := fileSize(d.file)
			if err := w.AddDump(d.source.Name, d.name, d.file); err != nil {
				return err
			}
			if !b.keep {
				if err := os.Remove(d.file); err != nil {
					return err
				}
			}
			b.m.Databases = append(b.m.Databases, manifest.Item{Source: d.source.Name, Name: d.name, Size: size, Type: d.source.Type})
		}
		for _, s := range files {
			ex, err := archive.NewExcluder(append(slices.Clone(s.Exclude), b.exclude...))
			if err != nil {
				return err
			}
			for _, p := range s.Paths {
				b.step("archive", p)
				r := w.AddPath(ctx, p, ex, s.FollowSymlinks)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				b.m.Warnings = append(b.m.Warnings, r.Warnings...)
				if r.Err != nil {
					b.miss(s.Name, p, r.Err)
				}
				if r.Err == nil || r.Files > 0 {
					b.m.Files = append(b.m.Files, manifest.Item{Source: s.Name, Name: r.Path, Size: r.Bytes})
				}
			}
		}
		return nil
	}
	err = add()
	sum, closeErr := w.Close()
	b.m.Size, b.m.SHA256, b.md5 = sum.Size, sum.SHA256, sum.MD5
	if err == nil {
		err = closeErr
	}
	if err != nil && ctx.Err() == nil {
		err = fmt.Errorf("write the archive: %w", err)
	}
	return err
}

func (b *backupRun) upload(ctx context.Context, store storage.Store, dir string) error {
	if b.m.Finished.IsZero() {
		b.m.Finished = b.Now().UTC()
	}
	text, err := json.MarshalIndent(withoutDetails(b.m), "", "  ")
	if err != nil {
		return err
	}
	return b.send(ctx, store, filepath.Join(b.work, b.m.Archive), dir, b.m, b.md5, text)
}

// withoutDetails leaves out reasons and warnings, because they name files and the manifest is not encrypted.
func withoutDetails(m manifest.Manifest) manifest.Manifest {
	m.Missing = slices.Clone(m.Missing)
	for i := range m.Missing {
		m.Missing[i].Reason = "see the log on the server"
	}
	if n := len(m.Warnings); n > 0 {
		m.Warnings = []string{fmt.Sprintf("%d warnings; see the log on the server", n)}
	}
	return m
}

func (e *Engine) TestJob(ctx context.Context, job string) []Check {
	c, sec, j, err := e.loadJob(job)
	if err != nil {
		return []Check{{Name: "settings", Err: e.safe(err)}}
	}
	var out []Check
	add := func(name string, err error) { out = append(out, Check{Name: name, Err: e.safe(err)}) }
	_, err = locker(j, sec, job)
	add("encryption", err)
	for _, name := range j.Destinations {
		store, err := e.openDestination(c, sec, name)
		if err == nil {
			err = withTime(ctx, store.Check)
		}
		add("destination "+name, err)
	}
	temp, err := os.MkdirTemp("", "snapback-test-")
	if err != nil {
		add("temporary folder", err)
		return out
	}
	defer os.RemoveAll(temp)
	for _, s := range j.Sources {
		if s.IsFiles() {
			for _, p := range s.Paths {
				f, err := os.Open(p)
				if err == nil {
					_ = f.Close()
				}
				add("files "+p, err)
			}
			continue
		}
		add("database server "+s.Name, withTime(ctx, func(ctx context.Context) error {
			return e.testSource(ctx, sourceConn(sec, job, s, temp), s)
		}))
	}
	return out
}

func withTime(ctx context.Context, f func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, checkTime)
	defer cancel()
	return f(ctx)
}

func (e *Engine) testSource(ctx context.Context, conn dbdump.Conn, s config.Source) error {
	d, err := e.OpenDB(conn)
	if err != nil {
		return err
	}
	if err := d.Tools(); err != nil {
		return err
	}
	if err := d.Ping(ctx); err != nil {
		return err
	}
	have, err := d.List(ctx)
	if err != nil {
		return err
	}
	if s.All && len(have) == 0 {
		return errors.New("no databases found")
	}
	if !s.All {
		for _, n := range s.Databases {
			if ok, err := d.Exists(ctx, n); err != nil || !ok {
				return errors.Join(err, fmt.Errorf("database %q does not exist", n))
			}
		}
	}
	return nil
}
