package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/archive"
	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/state"
)

// TestPrefix starts the name of every database a restore test makes. Such databases are not backed up.
const TestPrefix = "snapback_test_"

// tableBytes limits the table names of one backup, which every restore has to read.
const tableBytes = 4 << 20

const testMargin = 256 << 20

var ErrTestSkipped = errors.New("the restore test was skipped")

type TestRequest struct {
	Location Location
	ID       string
	Opener   *crypt.Opener
}

// testDump is a database of a backup, waiting to be loaded for a test.
type testDump struct {
	meta archive.DBMeta
	file string
}

// RestoreTest loads a backup into databases of its own, looks at them and removes them again.
func (e *Engine) RestoreTest(ctx context.Context, r TestRequest) (state.Test, error) {
	job := r.Location.Job
	c, sec, j, err := e.loadJob(job)
	if err != nil {
		return state.Test{}, err
	}
	if j.Encryption.Mode == "key" && r.Opener == nil {
		return state.Test{}, ErrNeedKey
	}
	work, done, err := e.lockedWork(ctx, place{config: c})
	if err != nil {
		return state.Test{}, err
	}
	defer done()
	t := state.Test{Started: e.Now()}
	t.ID, err = e.testBackup(ctx, c, sec, r, work)
	if errors.Is(err, crypt.ErrWrongKey) && r.Opener != nil {
		return t, e.safe(err)
	}
	return e.finishTest(ctx, c, sec, job, t, false, err)
}

func (e *Engine) testBackup(ctx context.Context, c config.Config, sec config.Secrets, r TestRequest, work string) (string, error) {
	p, err := e.openLoaded(c, sec, r.Location)
	if err != nil {
		return "", err
	}
	list, err := e.list(ctx, p)
	if err != nil {
		return "", err
	}
	entry, err := list.find(r.ID)
	if err != nil && r.ID == Latest {
		return "", fmt.Errorf("%w: %w", ErrTestSkipped, err)
	}
	if err != nil {
		return "", err
	}
	need := entry.Size
	for _, d := range entry.Databases {
		need += 2 * d.Size
	}
	if err := needSpace(work, need, "the restore test"); err != nil {
		return entry.ID, err
	}
	opener, err := e.restoreOpener(sec, RestoreRequest{Location: r.Location, Opener: r.Opener}, entry)
	if err != nil {
		return entry.ID, err
	}
	file, err := e.fetchEntry(ctx, p, entry, work)
	if err != nil {
		return entry.ID, err
	}
	b := &contents{file: file, opener: opener}
	meta, err := b.meta()
	if err != nil {
		return entry.ID, err
	}
	files := map[string]string{}
	var dumps []testDump
	for i, m := range meta.Databases {
		d := testDump{meta: m, file: filepath.Join(work, "test-"+strconv.Itoa(i)+".sql")}
		files[m.Source+"/"+m.Name] = d.file
		dumps = append(dumps, d)
	}
	e.step("verify", entry.Archive)
	if _, err := b.read(ctx, archive.Extract{Dumps: files}); err != nil {
		return entry.ID, err
	}
	return entry.ID, e.tryDumps(ctx, c, sec, r.Location.Job, work, dumps)
}

// finishTest writes down how a test ended and tells people about it.
func (e *Engine) finishTest(ctx context.Context, c config.Config, sec config.Secrets, job string, t state.Test, fromDumps bool, err error) (state.Test, error) {
	if ctx.Err() != nil {
		return t, errors.Join(ctx.Err(), e.safe(err))
	}
	if errors.Is(err, ErrNoSpace) || errors.Is(err, ErrNeedKey) {
		err = fmt.Errorf("%w: %w", ErrTestSkipped, err)
	}
	err = e.safe(err)
	t.Finished, t.Result = e.Now(), state.TestGood
	title, message := "restore test", "backup "+t.ID+" can be restored"
	if fromDumps {
		message = "the database dumps of backup " + t.ID + " can be loaded; the stored backup itself was not opened"
	}
	switch {
	case errors.Is(err, ErrTestSkipped):
		t.Result, t.Error, title, message = state.TestSkipped, err.Error(), "restore test skipped", err.Error()
	case err != nil:
		t.Result, t.Error, title, message = state.TestFailed, err.Error(), "restore test failed", err.Error()
	}
	if rerr := state.RecordTest(e.Paths, job, t); rerr != nil {
		e.step("warning", "could not write down the restore test: "+rerr.Error())
	}
	if err != nil || c.Jobs[job].NotifySuccess {
		e.notify(ctx, c, sec, job, title, message)
	}
	return t, err
}

func (e *Engine) tryDumps(ctx context.Context, c config.Config, sec config.Secrets, job, work string, dumps []testDump) error {
	if err := e.dropLeftovers(ctx, c, sec, job, work); err != nil {
		return err
	}
	var failed, noRoom []error
	for _, d := range dumps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.tryDump(ctx, c, sec, job, work, d); err != nil {
			err = fmt.Errorf("%s: %w", runner.Clean(d.meta.Name), err)
			if errors.Is(err, ErrNoSpace) {
				noRoom = append(noRoom, err)
			} else {
				failed = append(failed, err)
			}
		}
		_ = os.Remove(d.file)
	}
	if len(failed) > 0 {
		// Without the type of the errors about space: a test that found something wrong was not skipped.
		for _, err := range noRoom {
			failed = append(failed, errors.New(err.Error()))
		}
		return errors.Join(failed...)
	}
	return errors.Join(noRoom...)
}

func (e *Engine) tryDump(ctx context.Context, c config.Config, sec config.Secrets, job, work string, d testDump) error {
	f, err := os.Open(d.file)
	if err != nil {
		return err
	}
	defer f.Close()
	name, in, source := TestPrefix+randomText(), io.Reader(f), d.meta.Source
	var conn dbdump.Conn
	switch d.meta.Type {
	case "redis":
		e.step("test", d.meta.Name)
		return dbdump.CheckSnapshot(f)
	case "sqlite":
		name, conn = filepath.Join(work, name), dbdump.Conn{Type: "sqlite", TempDir: work}
		d.meta = archive.DBMeta{Name: d.meta.Name, Type: d.meta.Type}
	default:
		if source, conn, err = e.testConn(c, sec, job, source, d.meta.Type, work); err != nil {
			return err
		}
		if dbdump.Family(d.meta.Type) == "mysql" {
			in = dbdump.WithoutEvents(f)
		}
	}
	e.step("test", d.meta.Name)
	drv, err := e.OpenDB(conn)
	if err != nil {
		return err
	}
	if err := errors.Join(drv.Tools(), drv.Ping(ctx)); err != nil {
		return err
	}
	if ok, err := drv.CanCreate(ctx, name); err != nil {
		return err
	} else if !ok {
		return errors.New("its account may not make databases, which a test needs; allow that, or give the job a test server")
	}
	if err := e.roomToLoad(ctx, drv, fileSize(d.file)); err != nil {
		return err
	}
	roles, err := drv.MissingRoles(ctx, d.meta)
	if err != nil {
		return err
	}
	if len(roles) > 0 && source != config.TestServer {
		return fmt.Errorf("the server does not have these users any more: %s", strings.Join(roles, ", "))
	}
	if len(roles) > 0 {
		if err := drv.CreateRoles(ctx, roles); err != nil {
			return err
		}
	}
	made := state.TestDatabase{Job: job, Source: source, Name: name}
	if d.meta.Type != "sqlite" {
		// Written down first, so that the next test removes it when this one is killed.
		if err := state.AddTestDatabase(e.Paths, made); err != nil {
			return err
		}
	}
	err = e.tryLoad(ctx, drv, name, d.meta, in)
	if derr := dbdump.DropCopy(context.WithoutCancel(ctx), drv, name); derr != nil {
		return errors.Join(err, fmt.Errorf("the test database %s could not be removed: %w", name, derr))
	}
	if ferr := state.ForgetTestDatabase(e.Paths, made); ferr != nil {
		e.step("warning", ferr.Error())
	}
	return err
}

// roomToLoad keeps a test from filling the disk of the database server. Indexes and logs come on top of the data.
func (e *Engine) roomToLoad(ctx context.Context, drv dbdump.Driver, size int64) error {
	need, free := 3*size+testMargin, e.FreeSpace(ctx, drv)
	if free >= 0 && free < need {
		return fmt.Errorf("%w on the database server: the restore test needs %s, only %s are free", ErrNoSpace, SizeText(need), SizeText(free))
	}
	return nil
}

func (e *Engine) tryLoad(ctx context.Context, drv dbdump.Driver, name string, m archive.DBMeta, in io.Reader) error {
	if err := drv.Create(ctx, name, m); err != nil {
		return err
	}
	if err := drv.Load(ctx, name, in); err != nil {
		return err
	}
	if m.Type == "sqlite" {
		return nil
	}
	got, err := drv.Tables(ctx, name)
	if err != nil {
		return err
	}
	if len(m.Tables) == 0 && len(got) > 0 {
		e.step("warning", "the backup does not name the tables of "+m.Name+", so it is not known whether all of them came back")
	}
	lost := slices.DeleteFunc(slices.Clone(m.Tables), func(t string) bool {
		return slices.ContainsFunc(got, func(g string) bool { return strings.EqualFold(g, t) })
	})
	if len(lost) > 0 {
		return fmt.Errorf("%d of %d tables are missing after loading: %s", len(lost), len(m.Tables), strings.Join(lost[:min(5, len(lost))], ", "))
	}
	return nil
}

// testConn is the test server of the job, when it has one, or the server the backup came from.
func (e *Engine) testConn(c config.Config, sec config.Secrets, job, source, kind, work string) (string, dbdump.Conn, error) {
	if s := c.Jobs[job].Test.Server; s != nil {
		if dbdump.Family(s.Type) != dbdump.Family(kind) {
			return "", dbdump.Conn{}, fmt.Errorf("the test server is of type %s and cannot load a %s database", s.Type, kind)
		}
		own := *s
		own.Name = config.TestServer
		return own.Name, sourceConn(sec, job, own, work), nil
	}
	conn, err := e.targetConn(c, sec, job, DBTarget{Source: source}, work)
	return source, conn, err
}

// dropLeftovers removes the databases of tests that were killed.
func (e *Engine) dropLeftovers(ctx context.Context, c config.Config, sec config.Secrets, job, work string) error {
	left, err := state.TestDatabases(e.Paths, job)
	if err != nil {
		e.step("warning", err.Error())
	}
	var stuck []error
	for _, d := range left {
		if !strings.HasPrefix(d.Name, TestPrefix) {
			continue
		}
		var conn dbdump.Conn
		var err error
		if s := c.Jobs[job].Test.Server; d.Source != config.TestServer {
			conn, err = e.targetConn(c, sec, job, DBTarget{Source: d.Source}, work)
		} else if s == nil {
			err = errors.New("the test server is not in the settings any more")
		} else {
			own := *s
			own.Name = config.TestServer
			conn = sourceConn(sec, job, own, work)
		}
		gone := err != nil
		if err == nil {
			var drv dbdump.Driver
			if drv, err = e.OpenDB(conn); err == nil {
				err = dbdump.DropCopy(ctx, drv, d.Name)
			}
		}
		if err != nil {
			err = fmt.Errorf("%s, left by an earlier restore test, could not be removed: %w", d.Name, err)
			if gone {
				e.step("warning", e.safe(err).Error())
			} else {
				stuck = append(stuck, err)
			}
		}
		if err == nil || gone {
			_ = state.ForgetTestDatabase(e.Paths, d)
		}
	}
	return errors.Join(stuck...)
}

func randomText() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// heldBackup keeps the dumps of a backup that only the owner can open, so that they are tested after it is stored.
type heldBackup struct {
	work  string
	clean func()
	dumps []testDump
}

func (e *Engine) testDue(j config.Job, job string) bool {
	if j.Encryption.Mode != "key" || j.Test.Schedule == "" {
		return false
	}
	plan, err := config.ParseSchedule(j.Test.Schedule)
	if err != nil {
		return false
	}
	now := e.Now()
	tests, _ := state.Tests(e.Paths)
	last := tests[job].Started
	if last.IsZero() {
		last = j.Since
	}
	return last.IsZero() || !plan.Next(last.In(now.Location())).After(now)
}

// tablesOf reads the names that a backup made between two calls must hold.
func tablesOf(ctx context.Context, d dump, room int) []string {
	names, err := d.driver.Tables(ctx, d.name)
	size := 0
	for _, n := range names {
		size += len(n)
	}
	if err != nil || size > room {
		return nil
	}
	return names
}

func (b *backupRun) roomToKeep(ctx context.Context, c config.Config, job string, dumps []dump) bool {
	need := b.need
	for _, d := range dumps {
		need += fileSize(d.file)
	}
	err := needSpace(b.work, need, "the backup with its restore test")
	if err != nil {
		_, _ = b.finishTest(ctx, c, b.sec, job, state.Test{Started: b.Now()}, true, err)
	}
	return err == nil
}
