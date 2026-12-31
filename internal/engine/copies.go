package engine

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/retention"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// ErrCopy means that the main destination has the backup and another one does not.
var ErrCopy = errors.New("a copy of the backup failed")

// missed holds the backups that a destination still lacks, by job and destination.
type missed map[string]map[string][]string

func (e *Engine) missedFile() string { return filepath.Join(e.Paths.StateDir, "copies.json") }

func (e *Engine) readMissed() missed {
	m := missed{}
	if b, err := os.ReadFile(e.missedFile()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func (e *Engine) setMissed(job, destination string, ids []string) error {
	m := e.readMissed()
	if slices.Equal(m[job][destination], ids) {
		return nil
	}
	if m[job] == nil {
		m[job] = map[string][]string{}
	}
	m[job][destination] = ids
	maps.DeleteFunc(m[job], func(_ string, ids []string) bool { return len(ids) == 0 })
	maps.DeleteFunc(m, func(_ string, d map[string][]string) bool { return len(d) == 0 })
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return config.WriteFile(e.missedFile(), b)
}

// copies puts the finished backup in the other destinations of the job and tells which ones failed.
func (b *backupRun) copies(ctx context.Context, c config.Config, job string) map[string]string {
	failed := map[string]string{}
	for _, name := range c.Jobs[job].Destinations[1:] {
		ids := b.readMissed()[job][name]
		err := b.copyTo(ctx, c, job, name)
		if err != nil {
			ids = append(slices.Clone(ids), b.m.ID)
		} else if len(ids) > 0 {
			if ids, err = b.makeUp(ctx, c, job, name, ids); err != nil {
				err = fmt.Errorf("earlier backups are still missing there: %w", err)
			}
		}
		if werr := b.setMissed(job, name, ids); werr != nil {
			err = errors.Join(err, werr)
		}
		if err != nil {
			failed[name] = b.Redactor.String(err.Error())
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return failed
}

func (b *backupRun) copyTo(ctx context.Context, c config.Config, job, destination string) error {
	b.step("check", destination)
	store, err := b.openDestination(c, b.sec, destination)
	if err != nil {
		return err
	}
	if err := withTime(ctx, store.Check); err != nil {
		return err
	}
	dir := storage.Dir(c.Server, job) + "/"
	if _, err := store.Stat(ctx, dir+b.m.ID+manifest.Ext); err == nil {
		return errors.New("this is the same place as another destination of the job, so it holds no second copy; remove it from the job")
	} else if !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return b.upload(ctx, store, dir)
}

// makeUp copies earlier backups from the main destination, and returns the ones that are still missing.
func (b *backupRun) makeUp(ctx context.Context, c config.Config, job, destination string, ids []string) ([]string, error) {
	from, err := b.openLoaded(c, b.sec, Location{Job: job})
	if err != nil {
		return ids, err
	}
	have, err := b.list(ctx, from)
	if err != nil {
		return ids, err
	}
	to, err := b.openLoaded(c, b.sec, Location{Job: job, Destination: destination})
	if err != nil {
		return ids, err
	}
	there, err := b.pruner(ctx, to)
	if err != nil {
		return ids, err
	}
	var all []retention.Backup
	for _, e := range there.catalog.Entries {
		if e.Broken == "" {
			all = append(all, e.backup())
		}
	}
	var wanted []Entry
	for _, id := range ids {
		e, err := have.find(id)
		if err != nil || e.Broken != "" || slices.ContainsFunc(all, func(o retention.Backup) bool { return o.ID == id }) {
			continue
		}
		wanted, all = append(wanted, e), append(all, e.backup())
	}
	plan := retention.Decide(all, there.rules, there.now, time.Local)
	wanted = slices.DeleteFunc(wanted, func(e Entry) bool {
		return slices.ContainsFunc(plan.Decisions, func(d retention.Decision) bool { return d.Backup.ID == e.ID && !d.Keep })
	})
	var left []string
	var failed []error
	for _, e := range wanted {
		err := ctx.Err()
		if err == nil {
			err = b.bring(ctx, from, to, e)
		}
		if err != nil {
			left, failed = append(left, e.ID), append(failed, err)
		}
	}
	return left, errors.Join(failed...)
}

func (b *backupRun) bring(ctx context.Context, from, to place, e Entry) error {
	path, err := b.fetchEntry(ctx, from, e, b.work)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	sum, err := hashFile(path, md5.New())
	if err != nil {
		return err
	}
	text, err := os.ReadFile(filepath.Join(b.cache(from), e.ID+manifest.Ext))
	if err != nil {
		return err
	}
	if err := b.send(ctx, to.store, path, to.dir+"/", e.Manifest, sum, text); err != nil || !e.Pinned {
		return err
	}
	return to.store.Put(ctx, to.dir+"/"+e.ID+manifest.PinExt, []byte("pinned\n"))
}

// send uploads an archive and its manifest. The manifest comes last, because it makes the backup count.
func (e *Engine) send(ctx context.Context, store storage.Store, path, dir string, m manifest.Manifest, md5 string, text []byte) error {
	name := dir + m.Archive
	e.step("upload", m.Archive)
	err := store.Upload(ctx, path, name, e.progress("upload", m.Archive))
	if err == nil {
		e.step("verify", m.Archive)
		err = verifyUpload(ctx, store, name, m.Size, md5)
	}
	if err != nil {
		after, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTime)
		defer cancel()
		if derr := store.Delete(after, name); derr != nil && !errors.Is(derr, storage.ErrNotFound) {
			err = fmt.Errorf("%w; the incomplete upload %s could not be removed: %v", err, name, derr)
		}
		return fmt.Errorf("upload: %w", err)
	}
	if err := store.Put(ctx, dir+m.ID+manifest.Ext, text); err != nil {
		return fmt.Errorf("upload the manifest: %w", err)
	}
	return nil
}

func verifyUpload(ctx context.Context, store storage.Store, name string, size int64, sum string) error {
	o, err := store.Stat(ctx, name)
	if err != nil {
		return err
	}
	if o.Size != size {
		return fmt.Errorf("storage has %d bytes instead of %d", o.Size, size)
	}
	if o.MD5 != "" && o.MD5 != sum {
		return errors.New("the uploaded file differs from the local one")
	}
	return nil
}

// CopyFailures is one line about the destinations that failed.
func CopyFailures(failed map[string]string) string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(failed)) {
		out = append(out, name+": "+failed[name])
	}
	return strings.Join(out, "; ")
}
