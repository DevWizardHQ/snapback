package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/state"
)

var refresh = 30 * time.Second

const (
	keptFor  = 5 * time.Minute
	listTime = time.Minute
)

// kept is how many backups a job has in storage, as far as known.
type kept struct {
	count int
	err   error
	last  time.Time // the job's newest run when it was counted
	until time.Time
}

type dashboard struct {
	u       *env
	table   table
	jobs    []manage.Status
	err     error
	newer   string          // a version to update to
	moved   bool            // this machine is not the one the settings were made on
	pending map[string]bool // jobs that Snapback 1 still does
	clock   int
	loading int
	asked   string
}

func newDashboard(u *env) screen {
	return &dashboard{u: u, table: table{head: []string{"JOB", "LAST BACKUP", "NEXT", "KEPT"}}}
}

func (d *dashboard) Title() string { return "Snapback " + engine.Version }
func (d *dashboard) Leave() string { return "" }

func (d *dashboard) Init() tea.Cmd {
	d.asked, d.pending = "", map[string]bool{}
	look, tick := d.look(), d.read()
	for _, s := range d.jobs {
		d.pending[s.Name] = pendingV1(d.u, s) != nil
	}
	return tea.Batch(look, tick, d.count())
}

type lookedMsg struct{}

// look asks once a day whether there is a newer version.
func (d *dashboard) look() tea.Cmd {
	m := d.u.m
	if _, due := m.KnownUpdate(); due && d.u.now().Sub(d.u.looked) > time.Minute {
		d.u.looked = d.u.now()
		return d.u.tasks.aside(5*time.Second, func(ctx context.Context) tea.Msg {
			_ = m.LookForUpdate(ctx)
			return lookedMsg{}
		})
	}
	return nil
}

func (d *dashboard) read() tea.Cmd {
	d.newer, _ = d.u.m.KnownUpdate()
	d.jobs, d.err = d.u.m.Overview(d.u.now())
	if c, _, _, err := d.u.m.Settings(); err == nil {
		d.moved = d.u.m.Eng.IdentityChanged(c)
	}
	d.show()
	var tick tea.Cmd
	d.clock, tick = d.u.tasks.every(refresh)
	return tick
}

func (d *dashboard) show() {
	rows := make([]row, len(d.jobs))
	for i, s := range d.jobs {
		next := faint.Render("–")
		if !s.Next.IsZero() {
			next = when(s.Next, d.u.now())
		} else if s.Job.Enabled {
			next = faint.Render("by hand")
		}
		rows[i] = row{id: s.Name, cells: []string{s.Name, d.last(s), next, d.keptText(s)}}
	}
	d.table.set(rows)
	if i := slices.IndexFunc(rows, func(r row) bool { return r.id == d.u.made }); i >= 0 {
		d.table.at, d.u.made = i, ""
	}
}

func unproven(s manage.Status) string {
	if s.Job.Encryption.Mode == "key" {
		return "key not confirmed"
	}
	return "password not confirmed"
}

func (d *dashboard) last(s manage.Status) string {
	now := d.u.now()
	switch {
	case !s.Job.Enabled && !s.Job.Encryption.Saved:
		return off(unproven(s))
	case !s.Job.Enabled:
		return off("disabled")
	case s.Silent(now) && s.Good == nil:
		return warn("overdue, no backup yet")
	case s.Silent(now):
		return warn("overdue, last " + when(s.Good.Started, now))
	case s.Last == nil:
		return faint.Render("never")
	case len(s.Last.FailedCopies) > 0:
		return warn("copy failed " + when(s.Last.Started, now))
	case s.Last.Result == manifest.Complete:
		return good(pad(when(s.Last.Started, now), 16)+"  ") + engine.SizeText(s.Last.Size)
	case s.Last.Result == manifest.Partial:
		return warn("partial " + when(s.Last.Started, now))
	}
	return bad("failed " + when(s.Last.Started, now))
}

func (d *dashboard) keptText(s manage.Status) string {
	k, ok := d.u.kept[s.Name]
	switch {
	case !ok:
		return faint.Render("…")
	case k.err != nil:
		return yellow.Render("?")
	}
	return strconv.Itoa(k.count)
}

// count asks storage about one job at a time.
func (d *dashboard) count() tea.Cmd {
	if d.asked != "" {
		return nil
	}
	for _, s := range d.jobs {
		k, ok := d.u.kept[s.Name]
		if ok && k.last.Equal(started(s)) && d.u.now().Before(k.until) {
			continue
		}
		d.asked = s.Name
		var cmd tea.Cmd
		d.loading, cmd = load(d.u.tasks, func(ctx context.Context) (int, error) {
			ctx, cancel := context.WithTimeout(ctx, listTime)
			defer cancel()
			c, err := d.u.m.Eng.List(ctx, engine.Location{Job: s.Name})
			n := 0
			for _, e := range c.Entries {
				if e.Broken == "" {
					n++
				}
			}
			return n, err
		})
		return cmd
	}
	return nil
}

func started(s manage.Status) time.Time {
	if s.Last == nil {
		return time.Time{}
	}
	return s.Last.Started
}

func (d *dashboard) selected() *manage.Status {
	r := d.table.selected()
	for i := range d.jobs {
		if r != nil && d.jobs[i].Name == r.id {
			return &d.jobs[i]
		}
	}
	return nil
}

func (d *dashboard) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		if msg.id == d.clock {
			return d, tea.Batch(d.look(), d.read(), d.count())
		}
	case lookedMsg:
		d.newer, _ = d.u.m.KnownUpdate()
	case loaded[int]:
		if msg.ID != d.loading || errors.Is(msg.Err, context.Canceled) {
			return d, nil
		}
		for _, s := range d.jobs {
			if s.Name == d.asked {
				d.u.kept[s.Name] = kept{count: msg.Value, err: msg.Err, last: started(s), until: d.u.now().Add(keptFor)}
			}
		}
		d.asked = ""
		d.show()
		return d, d.count()
	case tea.KeyPressMsg:
		return d, d.key(msg.String())
	}
	return d, nil
}

func (d *dashboard) key(k string) tea.Cmd {
	if d.table.key(k) {
		return nil
	}
	switch k {
	case "n":
		return push(newJobForm(d.u, ""))
	case "s":
		return push(newSettings(d.u))
	case "l":
		return push(newLogs(d.u))
	case "i":
		return push(newServer(d.u))
	case "u":
		return push(newUpdate(d.u))
	case "d":
		return push(newDoctor(d.u))
	}
	s := d.selected()
	if s == nil {
		return nil
	}
	switch k {
	case "enter":
		return push(newJob(d.u, engine.Location{Job: s.Name}))
	case "b":
		return backUp(d.u, *s)
	case "r":
		return push(newRestore(d.u, engine.Location{Job: s.Name}, ""))
	case "p":
		return push(newPrune(d.u, engine.Location{Job: s.Name}))
	case "e":
		return edit(d.u, *s)
	}
	return nil
}

func backUp(u *env, s manage.Status) tea.Cmd {
	switch {
	case s.Job.Enabled:
		return push(newBackup(u, s.Name))
	case !s.Job.Encryption.Saved:
		return tell("Job " + s.Name + " cannot run: " + unproven(s) + ". Press e to confirm it.")
	}
	return tell("Job " + s.Name + " is disabled. The key e enables it.")
}

// edit opens what a job needs next: the proof, being enabled again, or its settings.
func edit(u *env, s manage.Status) tea.Cmd {
	if in := pendingV1(u, s); in != nil {
		return push(newTakeOver(u, in))
	}
	switch {
	case s.Job.Enabled:
		return push(newJobForm(u, s.Name))
	case !s.Job.Encryption.Saved:
		return push(newProof(u, s.Name))
	}
	return ask("Enable job "+s.Name+" again?", "Enable", act(u, "Enabling…", func(ctx context.Context) (string, error) {
		return "Job " + s.Name + " is enabled", u.m.EnableJob(ctx, s.Name, "")
	}, nil))
}

func (d *dashboard) Keys() []key.Binding {
	common := []key.Binding{bind("n", "New job"), bind("s", "Settings"), bind("l", "Logs"), bind("d", "Doctor"), bind("u", "Update"), bind("q", "Quit")}
	if d.moved {
		common = append([]key.Binding{bind("i", "Server")}, common...)
	}
	s := d.selected()
	if s == nil {
		return common
	}
	what := bind("e", "Edit")
	if !s.Job.Enabled {
		what = bind("e", "Enable")
	}
	return append([]key.Binding{bind("enter", "Open"), bind("b", "Backup"), bind("r", "Restore"), bind("p", "Prune"), what}, common...)
}

// problem explains the selected job.
func (d *dashboard) problem() string {
	s := d.selected()
	if s == nil {
		return ""
	}
	var out []string
	switch {
	case d.pending[s.Name]:
		out = append(out, "Snapback 1 is still in charge: press e to go on with the switch")
	case !s.Job.Enabled && !s.Job.Encryption.Saved:
		out = append(out, "the job waits until you confirm that its password or key is saved: press e")
	case !s.Job.Enabled:
	case s.Silent(d.u.now()):
		out = append(out, "the schedule did not run; check that cron is running on this server")
	case s.Last == nil:
	case s.Last.Result == manifest.Partial:
		for _, f := range s.Last.Missing {
			out = append(out, f.Source+"/"+f.Name+": "+f.Reason)
		}
	case s.Last.Result != manifest.Complete:
		out = append(out, s.Last.Error)
	}
	if s.Last != nil {
		for _, name := range slices.Sorted(maps.Keys(s.Last.FailedCopies)) {
			out = append(out, "copy to "+name+": "+s.Last.FailedCopies[name])
		}
	}
	if s.Test != nil && s.Test.Result != state.TestGood {
		out = append(out, "restore test of "+when(s.Test.Started, d.u.now())+" "+s.Test.Result+": "+s.Test.Error)
	}
	if k := d.u.kept[s.Name]; k.err != nil {
		out = append(out, "storage: "+d.u.text(k.err))
	}
	if len(out) == 0 {
		return ""
	}
	return s.Name + ": " + strings.Join(out, "\n")
}

func (d *dashboard) View(width, height int) string { return "\n" + d.view(width, height-1) }

func (d *dashboard) view(width, height int) string {
	if d.err != nil {
		return "\n" + wrap(bad(d.u.text(d.err)), width, "   ")
	}
	var top, bottom []string
	if d.moved {
		top = append(top, " "+warn("Nothing is pruned, because this is another machine than before. Press i."))
	}
	if d.newer != "" && d.u.installed == "" {
		top = append(top, " "+accent.Render("Version "+clean(d.newer)+" is available: press u"))
	}
	if len(d.jobs) == 0 {
		return strings.Join(append(top, "", "   No jobs yet. A job says what to back up, where to and when.", "", "   Press n to make one."), "\n")
	}
	if p := d.problem(); p != "" {
		lines := strings.Split(wrap(cleanLines(p), width, "   "), "\n")
		if len(lines) > 5 {
			lines = append(lines[:4], "   …")
		}
		bottom = append([]string{""}, lines...)
	}
	failed, seen := 0, 0
	for _, s := range d.jobs {
		if s.Job.Enabled {
			seen++
		}
		if s.Overdue || s.Job.Enabled && s.Last != nil && (s.Last.Result != manifest.Complete || len(s.Last.FailedCopies) > 0) ||
			s.Job.Enabled && s.Test != nil && s.Test.Result == state.TestFailed {
			failed++
		}
	}
	count := fmt.Sprintf("   %s, %d enabled", plural(len(d.jobs), "job"), seen)
	if failed > 0 {
		count += ", " + strconv.Itoa(failed) + " need attention"
	}
	bottom = append(bottom, "", faint.Render(count))
	top = append(top, d.table.view(width, height-len(top)-len(bottom)))
	return strings.Join(append(top, bottom...), "\n")
}
