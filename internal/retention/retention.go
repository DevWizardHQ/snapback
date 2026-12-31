// Package retention decides which backups to keep. It never touches storage.
package retention

import (
	"fmt"
	"sort"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

const partialLife = 7 * 24 * time.Hour

type Backup struct {
	ID              string
	Time            time.Time
	Size            int64
	Partial, Pinned bool
}

type Decision struct {
	Backup  Backup
	Keep    bool
	Reasons []string
}

type Plan struct {
	Decisions      []Decision
	OverLimitBytes int64
}

func Decide(b []Backup, r config.Retention, now time.Time, loc *time.Location) Plan {
	p := Plan{Decisions: make([]Decision, len(b))}
	for i := range b {
		p.Decisions[i].Backup = b[i]
	}
	sort.SliceStable(p.Decisions, func(i, j int) bool {
		return p.Decisions[i].Backup.Time.After(p.Decisions[j].Backup.Time)
	})

	var complete, counted []*Decision
	for i := range p.Decisions {
		d := &p.Decisions[i]
		if d.Backup.Pinned {
			d.keep("pinned")
		}
		if d.Backup.Partial {
			continue
		}
		complete = append(complete, d)
		if !d.Backup.Pinned {
			counted = append(counted, d)
		}
	}

	for _, rule := range []struct {
		name  string
		count int
		key   func(time.Time) string
	}{
		{"last", r.Last, func(t time.Time) string { return t.Format(time.RFC3339Nano) }},
		{"daily", r.Daily, func(t time.Time) string { return t.Format("2006-01-02") }},
		{"weekly", r.Weekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprint(y, w) }},
		{"monthly", r.Monthly, func(t time.Time) string { return t.Format("2006-01") }},
		{"yearly", r.Yearly, func(t time.Time) string { return t.Format("2006") }},
	} {
		used, previous := 0, ""
		for _, d := range counted {
			if used == rule.count {
				break
			}
			if key := rule.key(d.Backup.Time.In(loc)); key != previous {
				d.keep(rule.name)
				previous = key
				used++
			}
		}
	}

	if r.KeepAllDays > 0 {
		cutoff := now.AddDate(0, 0, -r.KeepAllDays)
		for _, d := range counted {
			if !d.Backup.Time.Before(cutoff) {
				d.keep(fmt.Sprintf("within %d days", r.KeepAllDays))
			}
		}
	}
	if len(complete) > 0 && !complete[0].Keep {
		complete[0].keep("newest complete")
	}
	for i := range p.Decisions {
		d := &p.Decisions[i]
		if !d.Backup.Partial || d.Keep {
			continue
		}
		replaced := len(complete) > 0 && complete[0].Backup.Time.After(d.Backup.Time)
		if replaced && now.Sub(d.Backup.Time) > partialLife {
			d.Reasons = []string{"old partial"}
		} else {
			d.keep("recent partial")
		}
	}
	if r.MaxSizeMB > 0 {
		p.applyLimit(r, complete)
	}
	for i := range p.Decisions {
		if d := &p.Decisions[i]; len(d.Reasons) == 0 {
			d.Reasons = []string{"no rule keeps it"}
		}
	}
	return p
}

func (d *Decision) keep(reason string) {
	d.Keep = true
	d.Reasons = append(d.Reasons, reason)
}

func (p *Plan) applyLimit(r config.Retention, complete []*Decision) {
	protected := map[*Decision]bool{}
	for _, d := range complete[:min(max(r.Last, 1), len(complete))] {
		protected[d] = true
	}
	over := -r.MaxSizeMB << 20
	for i := range p.Decisions {
		if p.Decisions[i].Keep {
			over += p.Decisions[i].Backup.Size
		}
	}
	for _, partial := range []bool{true, false} {
		for i := len(p.Decisions) - 1; i >= 0 && over > 0; i-- {
			d := &p.Decisions[i]
			if !d.Keep || d.Backup.Pinned || protected[d] || d.Backup.Partial != partial {
				continue
			}
			d.Keep, d.Reasons = false, []string{"size limit"}
			over -= d.Backup.Size
		}
	}
	p.OverLimitBytes = max(over, 0)
}
