package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/retention"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

const (
	archiveMissing = "archive missing"
	sizeDiffers    = "archive size differs"
	Latest         = "latest"
)

// Location names a job's backups. An empty Destination is the job's own, an
// empty Server is this server.
type Location struct{ Destination, Server, Job string }

type Entry struct {
	manifest.Manifest
	Pinned bool
	Broken string
}

func (e Entry) backup() retention.Backup {
	return retention.Backup{ID: e.ID, Time: e.Started, Size: e.Size, Partial: e.Result == manifest.Partial, Pinned: e.Pinned}
}

type Catalog struct {
	Entries        []Entry
	Incomplete, V1 []storage.Object
}

func (c Catalog) find(id string) (Entry, error) {
	for _, e := range c.Entries {
		if e.ID == id || id == Latest && e.Broken == "" && e.Result == manifest.Complete {
			return e, nil
		}
	}
	if id == Latest {
		return Entry{}, errors.New("there is no complete backup yet")
	}
	return Entry{}, missingBackup(id)
}

var errNoBackup = errors.New("no such backup")

func missingBackup(id string) error {
	return &safeError{text: fmt.Sprintf("backup %q does not exist", id), err: errNoBackup}
}

// place is a Location with its settings and storage opened.
type place struct {
	Location
	config  config.Config
	secrets config.Secrets
	store   storage.Store
	dir     string
}

func (e *Engine) open(l Location) (place, error) {
	c, sec, err := e.load()
	if err != nil {
		return place{}, err
	}
	return e.openLoaded(c, sec, l)
}

func (e *Engine) openLoaded(c config.Config, sec config.Secrets, l Location) (place, error) {
	p := place{Location: l, config: c, secrets: sec}
	if !config.ValidName(l.Job) {
		return p, fmt.Errorf("job name %q is not valid", l.Job)
	}
	if l.Destination == "" {
		j, ok := c.Jobs[l.Job]
		if !ok {
			return p, fmt.Errorf("job %q does not exist; see: snapback job list", l.Job)
		}
		p.Destination = j.Destinations[0]
	}
	server := l.Server
	if server == "" {
		if c.Server.Name == "" || c.Server.ID == "" {
			return p, errors.New("this server has no name yet; run: snapback server init <name>")
		}
		server = storage.ServerDir(c.Server)
	}
	if !plainName(server) {
		return p, fmt.Errorf("server %q is not valid", server)
	}
	p.dir = server + "/" + l.Job
	var err error
	p.store, err = e.openDestination(c, sec, p.Destination)
	return p, err
}

func plainName(s string) bool {
	return filepath.IsLocal(s) && s != "." && !strings.ContainsAny(s, "/\\")
}

func (e *Engine) List(ctx context.Context, l Location) (Catalog, error) {
	p, err := e.open(l)
	if err != nil {
		return Catalog{}, err
	}
	c, err := e.list(ctx, p)
	return c, e.safe(err)
}

func (e *Engine) cache(p place) string {
	return filepath.Join(e.Paths.StateDir, "cache", p.Destination, filepath.FromSlash(p.dir))
}

func (e *Engine) list(ctx context.Context, p place) (Catalog, error) {
	var c Catalog
	cache := e.cache(p)
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return c, err
	}
	if err := p.store.Sync(ctx, p.dir, "*"+manifest.Ext, cache); err != nil {
		return c, fmt.Errorf("read the backup list: %w", err)
	}
	objects, err := p.store.List(ctx, p.dir)
	if err != nil {
		return c, fmt.Errorf("read the backup list: %w", err)
	}
	byName := map[string]storage.Object{}
	for _, o := range objects {
		byName[o.Name] = o
	}
	for _, o := range objects {
		if id, ok := p.ownID(o.Name, manifest.ArchiveExt); ok {
			if _, ok := byName[id+manifest.Ext]; !ok {
				c.Incomplete = append(c.Incomplete, o)
			}
		}
		id, ok := p.ownID(o.Name, manifest.Ext)
		if !ok {
			continue
		}
		entry := p.read(filepath.Join(cache, o.Name), id)
		archive, ok := byName[id+manifest.ArchiveExt]
		_, entry.Pinned = byName[id+manifest.PinExt]
		if entry.Broken == "" && !ok {
			entry.Broken = archiveMissing
		} else if entry.Broken == "" && archive.Size != entry.Size {
			entry.Broken = sizeDiffers
		}
		c.Entries = append(c.Entries, entry)
	}
	slices.SortStableFunc(c.Entries, func(a, b Entry) int {
		if n := b.Started.Compare(a.Started); n != 0 {
			return n
		}
		return strings.Compare(b.ID, a.ID)
	})
	if j := p.config.Jobs[p.Job]; p.Server == "" && j.V1Prefix != "" && p.Destination == j.Destinations[0] {
		c.V1, err = v1Backups(ctx, p.store, j.V1Prefix)
	}
	return c, err
}

func (p place) ownID(name, ext string) (string, bool) {
	id, ok := strings.CutSuffix(name, ext)
	return id, ok && manifest.ValidID(id) && strings.HasPrefix(id, p.Job+"_")
}

func (p place) read(file, id string) Entry {
	broken := func(err error) Entry {
		return Entry{Manifest: manifest.Manifest{ID: id, Job: p.Job}, Broken: "manifest cannot be used: " + err.Error()}
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return broken(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		return broken(err)
	}
	if m.ID != id || storage.Dir(config.Server{Name: m.ServerName, ID: m.ServerID}, m.Job) != p.dir {
		return broken(errors.New("it belongs to another server, job or backup"))
	}
	return Entry{Manifest: m}
}

func v1Backups(ctx context.Context, store storage.Store, prefix string) ([]storage.Object, error) {
	objects, err := store.List(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("read the v1 backups: %w", err)
	}
	rule := regexp.MustCompile(`^` + regexp.QuoteMeta(prefix) + `_((db|files)_)?\d{4}-\d{2}-\d{2}_\d{6}\.zip$`)
	return slices.DeleteFunc(objects, func(o storage.Object) bool { return !rule.MatchString(o.Name) }), nil
}

// Browse finds the servers and jobs that have backups in a destination.
func (e *Engine) Browse(ctx context.Context, destination string) ([]Location, error) {
	c, sec, err := e.load()
	if err != nil {
		return nil, err
	}
	store, err := e.openDestination(c, sec, destination)
	if err != nil {
		return nil, err
	}
	servers, err := store.Dirs(ctx, "")
	if err != nil {
		return nil, e.safe(err)
	}
	var out []Location
	for _, server := range servers {
		if !plainName(server) {
			continue
		}
		jobs, err := store.Dirs(ctx, server)
		if err != nil {
			return nil, e.safe(err)
		}
		for _, job := range jobs {
			l := Location{Destination: destination, Server: server, Job: job}
			p, err := e.openLoaded(c, sec, l)
			if err != nil {
				continue
			}
			found, err := e.list(ctx, p)
			if err != nil {
				return nil, e.safe(err)
			}
			if slices.ContainsFunc(found.Entries, func(e Entry) bool { return e.ServerID != "" }) {
				out = append(out, l)
			}
		}
	}
	return out, nil
}
