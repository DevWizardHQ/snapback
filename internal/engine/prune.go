package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/retention"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// Pruner lists the backups once, so rules can be tried without asking storage again.
type Pruner struct {
	catalog Catalog
	rules   config.Retention
	now     time.Time
}

func (e *Engine) Pruner(ctx context.Context, job string) (*Pruner, error) {
	p, err := e.open(Location{Job: job})
	if err != nil {
		return nil, err
	}
	out, err := e.pruner(ctx, p)
	return out, e.safe(err)
}

func (e *Engine) pruner(ctx context.Context, p place) (*Pruner, error) {
	c, err := e.list(ctx, p)
	return &Pruner{catalog: c, rules: p.config.Jobs[p.Job].Retention, now: e.Now()}, err
}

func (p *Pruner) Rules() config.Retention { return p.rules }

// PlanPrune changes nothing. Without rules it uses the job's saved ones.
func (e *Engine) PlanPrune(ctx context.Context, job string, r *config.Retention) (retention.Plan, error) {
	p, err := e.Pruner(ctx, job)
	if err != nil {
		return retention.Plan{}, err
	}
	if r == nil {
		r = &p.rules
	}
	return p.Plan(*r)
}

func (p *Pruner) Plan(rules config.Retention) (retention.Plan, error) {
	if err := rules.Validate(); err != nil {
		return retention.Plan{}, err
	}
	var good []retention.Backup
	var leftovers []retention.Decision
	for _, entry := range p.catalog.Entries {
		b := retention.Backup{ID: entry.ID, Time: entry.Started, Size: entry.Size, Partial: entry.Result == manifest.Partial, Pinned: entry.Pinned}
		switch {
		case entry.Broken == "":
			good = append(good, b)
		case entry.Broken == archiveMissing && !entry.Pinned:
			b.Size = 0
			leftovers = append(leftovers, retention.Decision{Backup: b, Reasons: []string{archiveMissing}})
		}
	}
	plan := retention.Decide(good, rules, p.now, time.Local)
	plan.Decisions = append(plan.Decisions, leftovers...)
	return plan, nil
}

func (e *Engine) Prune(ctx context.Context, job string, plan retention.Plan) (int, error) {
	unlock, err := state.Lock(ctx, e.Paths, func() { e.step("check", "waiting for another run to finish") })
	if err != nil {
		return 0, err
	}
	defer unlock()
	p, err := e.open(Location{Job: job})
	if err != nil {
		return 0, err
	}
	if e.IdentityChanged(p.config) {
		return 0, errors.New("this machine is not the one Snapback was set up on; see: snapback server")
	}
	n, err := e.pruneLocked(ctx, p, plan)
	return n, e.safe(err)
}

func (e *Engine) pruneLocked(ctx context.Context, p place, plan retention.Plan) (deleted int, err error) {
	if !slices.ContainsFunc(plan.Decisions, func(d retention.Decision) bool { return !d.Keep }) {
		return 0, nil
	}
	c, err := e.list(ctx, p)
	if err != nil {
		return 0, err
	}
	newest, _ := c.find(Latest)
	for _, d := range plan.Decisions {
		entry, err := c.find(d.Backup.ID)
		if d.Keep || err != nil || entry.Pinned || entry.ID == newest.ID || entry.Broken != "" && entry.Broken != archiveMissing {
			continue
		}
		e.step("prune", entry.ID)
		for _, name := range []string{entry.Archive, entry.ID + manifest.Ext} {
			if err := p.store.Delete(ctx, p.dir+"/"+name); err != nil && !errors.Is(err, storage.ErrNotFound) {
				return deleted, fmt.Errorf("delete %s: %w", name, err)
			}
		}
		deleted++
	}
	return deleted, nil
}

func (e *Engine) pruneSaved(ctx context.Context, c config.Config, sec config.Secrets, job string) (string, error) {
	p, err := e.openLoaded(c, sec, Location{Job: job})
	if err != nil {
		return "", err
	}
	list, err := e.pruner(ctx, p)
	if err != nil {
		return "", err
	}
	plan, err := list.Plan(list.rules)
	if err != nil {
		return "", err
	}
	if _, err := e.pruneLocked(ctx, p, plan); err != nil {
		return "", err
	}
	if plan.OverLimitBytes > 0 {
		return fmt.Sprintf("the backups are %s over the size limit, but nothing more may be deleted", SizeText(plan.OverLimitBytes)), nil
	}
	return "", nil
}

func (e *Engine) Pin(ctx context.Context, job, id string, on bool) error {
	unlock, err := state.Lock(ctx, e.Paths, func() { e.step("check", "waiting for another run to finish") })
	if err != nil {
		return err
	}
	defer unlock()
	p, err := e.open(Location{Job: job})
	if err != nil {
		return err
	}
	c, err := e.list(ctx, p)
	if err != nil {
		return e.safe(err)
	}
	entry, err := c.find(id)
	if err != nil {
		return err
	}
	name := p.dir + "/" + entry.ID + manifest.PinExt
	if on {
		return e.safe(p.store.Put(ctx, name, []byte("pinned\n")))
	}
	if err := p.store.Delete(ctx, name); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return e.safe(err)
	}
	return nil
}

func (e *Engine) DeleteV1(ctx context.Context, job string, names []string) error {
	p, err := e.open(Location{Job: job})
	if err != nil {
		return err
	}
	c, err := e.list(ctx, p)
	if err != nil {
		return e.safe(err)
	}
	for _, n := range names {
		if !slices.ContainsFunc(c.V1, func(o storage.Object) bool { return o.Name == n }) {
			return fmt.Errorf("%q is not a v1 backup of job %s", n, job)
		}
	}
	for _, n := range names {
		if err := p.store.Delete(ctx, n); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return e.safe(fmt.Errorf("delete %s: %w", n, err))
		}
	}
	return nil
}
