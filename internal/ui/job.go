package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/manifest"
	"github.com/DevWizardHQ/snapback/internal/state"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// jobScreen shows the backups of one job, of this server or of another one.
type jobScreen struct {
	u       *env
	at      engine.Location
	status  *manage.Status // nil for another server's job
	catalog engine.Catalog
	table   table
	loading int
	err     error
	read    bool
	changes int
}

func newJob(u *env, l engine.Location) screen {
	return &jobScreen{u: u, at: l, table: table{head: []string{"MADE", "SIZE", "STATE", "", "HOLDS"}}}
}

func (s *jobScreen) Title() string {
	if s.at.Server != "" {
		return s.at.Server + " › " + s.at.Job
	}
	return place(s.at)
}

// place names a job, and the destination when it is not the main one.
func place(at engine.Location) string {
	if at.Server != "" || at.Destination == "" {
		return at.Job
	}
	return at.Job + " › " + at.Destination
}

// next is the destination after the one that is shown. The main one is empty in a location.
func (s *jobScreen) next() (name, location string) {
	if s.status == nil || len(s.status.Job.Destinations) < 2 {
		return "", ""
	}
	all := s.status.Job.Destinations
	i := (max(0, slices.Index(all, s.at.Destination)) + 1) % len(all)
	if i == 0 {
		return all[0], ""
	}
	return all[i], all[i]
}

func (s *jobScreen) Leave() string { return "" }

func (s *jobScreen) Init() tea.Cmd {
	s.status = nil
	if s.at.Server == "" {
		all, err := s.u.m.Overview(s.u.now())
		if i := slices.IndexFunc(all, func(o manage.Status) bool { return o.Name == s.at.Job }); i >= 0 {
			s.status = &all[i]
		} else if err == nil {
			err = errors.New("job " + s.at.Job + " does not exist any more")
		}
		if err != nil {
			s.err = err
			return nil
		}
	}
	if s.read && s.changes == s.u.changes {
		return nil
	}
	return s.reload()
}

func (s *jobScreen) reload() (cmd tea.Cmd) {
	s.err, s.changes = nil, s.u.changes
	at := s.at
	s.loading, cmd = load(s.u.tasks, func(ctx context.Context) (engine.Catalog, error) { return s.u.m.Eng.List(ctx, at) })
	return cmd
}

func (s *jobScreen) show() {
	now := s.u.now()
	var rows []row
	for _, e := range s.catalog.Entries {
		made, size := when(e.Started, now), engine.SizeText(e.Size)
		if e.Started.IsZero() {
			made, size = clean(e.ID), ""
		}
		pinned := ""
		if e.Pinned {
			pinned = accent.Render("pinned")
		}
		rows = append(rows, row{id: e.ID, cells: []string{made, size, entryState(e), pinned, holds(e.Manifest)}})
	}
	for _, o := range s.catalog.Incomplete {
		rows = append(rows, row{id: o.Name, cells: []string{when(o.ModTime, now), engine.SizeText(o.Size), warn("incomplete upload"), "", ""}})
	}
	for _, o := range s.catalog.V1 {
		rows = append(rows, row{id: o.Name, cells: []string{when(o.ModTime, now), engine.SizeText(o.Size), faint.Render("v1"), "", clean(o.Name)}})
	}
	s.table.set(rows)
}

func entryState(e engine.Entry) string {
	switch {
	case e.Broken != "":
		return bad("broken: " + clean(e.Broken))
	case e.Result == manifest.Partial:
		return warn("partial")
	}
	return good("complete")
}

func holds(m manifest.Manifest) string {
	var names []string
	for _, d := range m.Databases {
		names = append(names, clean(d.Name))
	}
	if len(m.Files) > 0 {
		names = append(names, "files")
	}
	return strings.Join(names, ", ")
}

func (s *jobScreen) entry() *engine.Entry {
	r := s.table.selected()
	for i := range s.catalog.Entries {
		if r != nil && s.catalog.Entries[i].ID == r.id {
			return &s.catalog.Entries[i]
		}
	}
	return nil
}

func (s *jobScreen) old() *storage.Object {
	r := s.table.selected()
	for i := range s.catalog.V1 {
		if r != nil && s.catalog.V1[i].Name == r.id {
			return &s.catalog.V1[i]
		}
	}
	return nil
}

func (s *jobScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loaded[engine.Catalog]:
		if msg.ID != s.loading {
			return s, nil
		}
		if s.err = msg.Err; s.err == nil {
			s.catalog, s.read = msg.Value, true
			s.show()
		}
	case tea.KeyPressMsg:
		if k := msg.String(); !s.table.key(k) {
			return s, s.key(k)
		}
	}
	return s, nil
}

func (s *jobScreen) key(k string) tea.Cmd {
	e, old := s.entry(), s.old()
	switch {
	case k == "ctrl+r":
		return s.reload()
	case k == "enter" && e != nil:
		return push(newDetails(s.u, s.at, *e))
	case k == "enter" && old != nil:
		return push(&pager{title: old.Name, lines: oldText(*old, s.u), choices: []choice{{"r", "Restore", open(func() screen { return newRestore(s.u, s.at, old.Name) })}}})
	case k == "r" && (e != nil || old != nil):
		return push(newRestore(s.u, s.at, s.table.selected().id))
	case k == "v" && e != nil:
		return push(newVerify(s.u, s.at, e.ID))
	case k == "d" && e != nil:
		return push(newDownload(s.u, s.at, e.ID))
	case s.status == nil:
		return nil
	}
	switch {
	case k == "space" && e != nil:
		id, on, done := e.ID, !e.Pinned, "Pinned: this backup is not pruned"
		if !on {
			done = "This backup may be pruned again"
		}
		return act(s.u, "Saving…", func(ctx context.Context) (string, error) { return done, s.u.m.Eng.Pin(ctx, s.at.Job, id, on) }, nil)
	case k == "o":
		name, to := s.next()
		if name == "" {
			return nil
		}
		s.at.Destination, s.read, s.catalog = to, false, engine.Catalog{}
		s.show()
		return s.reload()
	case k == "b":
		return backUp(s.u, *s.status)
	case k == "p":
		return push(newPrune(s.u, s.at))
	case k == "e":
		return edit(s.u, *s.status)
	case k == "t":
		return push(newRun(s.u, s.at.Job+" › Test", "", func(ctx context.Context) (outcome, error) { o, _ := checks(ctx, s.u, s.at.Job); return o, nil }))
	case k == "x":
		return push(newMore(s.u, s.at.Job, len(s.catalog.V1) > 0))
	}
	return nil
}

func (s *jobScreen) Keys() []key.Binding {
	var out []key.Binding
	add := func(on bool, k, help string) {
		if on {
			out = append(out, bind(k, help))
		}
	}
	e, own := s.entry(), s.status != nil
	add(e != nil || s.old() != nil, "enter", "Details")
	add(own, "b", "Backup")
	add(e != nil || s.old() != nil, "r", "Restore")
	add(own, "p", "Prune")
	add(own && e != nil, "space", "Pin")
	add(e != nil, "v", "Verify")
	add(e != nil, "d", "Download")
	add(own && s.status != nil && s.status.Job.Enabled, "e", "Edit")
	add(own && s.status != nil && !s.status.Job.Enabled, "e", "Enable")
	other, _ := s.next()
	add(other != "", "o", "Look in "+other)
	add(own, "t", "Test")
	add(own, "x", "More")
	add(s.err != nil, "ctrl+r", "Read again")
	return append(out, bind("esc", "Back"))
}

func (s *jobScreen) View(width, height int) string { return "\n" + s.view(width, height-1) }

func (s *jobScreen) view(width, height int) string {
	var top []string
	if s.status != nil {
		j := s.status.Job
		state := scheduleText(j.Schedule) + " to " + strings.Join(j.Destinations, ", ")
		if !j.Enabled {
			state = "disabled; would run " + state
		}
		top = append(top, faint.Render("   "+state), faint.Render("   keeps "+retentionText(j.Rules(s.at.Destination))))
		if text := testResult(s.status, s.u.now()); text != "" {
			top = append(top, "   "+text)
		}
		top = append(top, "")
	}
	switch {
	case s.err != nil:
		return strings.Join(append(top, wrap(bad(s.u.text(s.err)), width, "   ")), "\n")
	case !s.read:
		return strings.Join(append(top, "   Reading the backup list…"), "\n")
	case len(s.table.rows) == 0:
		return strings.Join(append(top, "   No backups yet."), "\n")
	}
	var total int64
	for _, e := range s.catalog.Entries {
		total += e.Size
	}
	bottom := faint.Render(fmt.Sprintf("   %s, %s", plural(len(s.catalog.Entries), "backup"), engine.SizeText(total)))
	return strings.Join(append(top, s.table.view(width, height-len(top)-2), "", bottom), "\n")
}

// testResult says how the last restore test ended.
func testResult(s *manage.Status, now time.Time) string {
	if s.Test == nil {
		return ""
	}
	at := when(s.Test.Started, now)
	switch s.Test.Result {
	case state.TestGood:
		return faint.Render("restore test good, " + at)
	case state.TestSkipped:
		return warn("restore test skipped, " + at)
	}
	return bad("restore test failed, " + at)
}

func oldText(o storage.Object, u *env) []string {
	return []string{clean(o.Name), "", "made by Snapback 1", "size " + engine.SizeText(o.Size) + ", stored " + when(o.ModTime, u.now()), "",
		"The rules of this job do not prune it."}
}

func newDetails(u *env, at engine.Location, e engine.Entry) screen {
	field := func(name, value string) string { return faint.Render(pad(name, 13)) + clean(value) }
	lines := []string{entryState(e), "", field("ID", e.ID)}
	if !e.Started.IsZero() {
		lines = append(lines, field("Made", e.Started.In(u.now().Location()).Format("2006-01-02 15:04:05")+", took "+clock(e.Finished.Sub(e.Started))),
			field("Server", e.ServerName), field("Size", engine.SizeText(e.Size)), field("Locked with", map[string]string{"password": "password", "key": "key pair"}[e.Encryption]))
	}
	if e.Pinned {
		lines = append(lines, field("Pinned", "it is not pruned"))
	}
	for _, part := range []struct {
		title string
		items []manifest.Item
	}{{"Databases", e.Databases}, {"Files", e.Files}} {
		if len(part.items) > 0 {
			lines = append(lines, "", bold.Render(part.title))
		}
		for _, i := range part.items {
			lines = append(lines, pad(engine.SizeText(i.Size), 10)+clean(i.Name))
		}
	}
	if len(e.Missing) > 0 {
		lines = append(lines, "", bold.Render("Missing"))
		lines = append(lines, missing(e.Missing)...)
	}
	for _, w := range e.Warnings {
		lines = append(lines, warn(clean(w)))
	}
	choices := []choice{
		{"r", "Restore", open(func() screen { return newRestore(u, at, e.ID) })},
		{"v", "Verify", open(func() screen { return newVerify(u, at, e.ID) })},
		{"d", "Download", open(func() screen { return newDownload(u, at, e.ID) })}}
	if at.Server == "" {
		choices = append(choices, choice{"t", "Test a restore", open(func() screen { return newRestoreTest(u, at, e.ID) })})
	}
	return &pager{title: at.Job + " › " + when(e.Started, u.now()), lines: lines, choices: choices}
}

// newRestoreTest loads a backup for a try. It asks for the private key when only the owner has it.
func newRestoreTest(u *env, at engine.Location, id string) screen {
	title := at.Job + " › Restore test"
	run := func(o *crypt.Opener) screen {
		return newRun(u, title, "Stop this test? What it made is removed.", func(ctx context.Context) (outcome, error) {
			t, err := u.m.Eng.RestoreTest(ctx, engine.TestRequest{Location: at, ID: id, Opener: o})
			if err != nil {
				return outcome{}, err
			}
			u.m.Log.Write(at.Job + ": backup " + t.ID + " can be restored")
			return outcome{Lines: []string{good("backup " + t.ID + " can be restored"), "", faint.Render("It was loaded, checked and removed again.")}}, nil
		})
	}
	c, _, _, _ := u.m.Settings()
	if c.Jobs[at.Job].Encryption.Mode != "key" {
		return run(nil)
	}
	var key string
	var req engine.RestoreRequest
	return newForm(u, title, &key, []page{{forget: &key, fields: func() []huh.Field { return keyFields(&key) }, check: func() job {
		err := unlock(u, &req, key)
		return only(func(context.Context) error { return err })
	}}}, func() tea.Cmd { return replace(run(req.Opener)) })
}

func newVerify(u *env, at engine.Location, id string) screen {
	return newRun(u, at.Job+" › Verify", "", func(ctx context.Context) (outcome, error) {
		if err := u.m.Eng.Verify(ctx, at, id); err != nil {
			return outcome{}, err
		}
		return outcome{Lines: []string{good(id + " is intact")}}, nil
	})
}

// folderPath is the full path of what the person typed.
func folderPath(s string) (string, error) {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		s = filepath.Join(home, rest)
	}
	return filepath.Abs(s)
}

func newDownload(u *env, at engine.Location, id string) screen {
	dir, _ := os.Getwd()
	return newForm(u, at.Job+" › Download", &dir, []page{{fields: one(func() huh.Field {
		return input("Folder", "where to save it; it is made when it does not exist", &dir, required("the folder"))
	})}}, func() tea.Cmd {
		to, err := folderPath(dir)
		return replace(newRun(u, at.Job+" › Download", "Stop this download?", func(ctx context.Context) (outcome, error) {
			if err != nil {
				return outcome{}, err
			}
			path, err := u.m.Eng.Download(ctx, at, id, to)
			if err != nil {
				return outcome{}, err
			}
			return outcome{Lines: []string{good("saved, still encrypted:"), "", clean(path)}}, nil
		}))
	})
}

// newMore holds what is not needed often.
func newMore(u *env, job string, old bool) screen {
	return &list{u: u, title: job + " › More", rows: func(c config.Config) []row {
		j := c.Jobs[job]
		var out []row
		if j.Enabled {
			out = append(out, row{id: "disable", cells: []string{"Disable", faint.Render("it does not run any more, until you enable it")}})
		} else {
			out = append(out, row{id: "edit", cells: []string{"Edit", faint.Render("change the disabled job")}})
		}
		if old {
			out = append(out, row{id: "old", cells: []string{"Backups of Snapback 1", faint.Render("choose which ZIP files to delete")}})
		}
		out = append(out, row{id: "test", cells: []string{"Test a restore", faint.Render("load the newest backup for a try, and remove it again")}})
		return append(out, row{id: "remove", cells: []string{"Remove", faint.Render("the job; its backups stay")}})
	}, actions: []action{{"enter", "Open", true, func(id string) tea.Cmd {
		switch id {
		case "disable":
			return act(u, "Saving…", func(ctx context.Context) (string, error) {
				return "Job " + job + " is disabled", u.m.DisableJob(ctx, job)
			}, pop())
		case "edit":
			return replace(newJobParts(u, job))
		case "old":
			return replace(newOld(u, job))
		case "test":
			return replace(newRestoreTest(u, engine.Location{Job: job}, engine.Latest))
		}
		return push(typeName(u, job+" › Remove", "Job "+job+" and its schedule will be removed. Its backups stay in storage, and this server keeps the password to open them.", job,
			func() tea.Cmd {
				return act(u, "Removing…", func(ctx context.Context) (string, error) {
					return "Job " + job + " was removed", u.m.RemoveJob(ctx, job)
				}, home())
			}))
	}}}}
}

// oldScreen deletes chosen backups of Snapback 1.
type oldScreen struct {
	u       *env
	job     string
	objects []storage.Object
	table   table
	loading int
	read    bool
	err     error
}

func newOld(u *env, job string) screen {
	return &oldScreen{u: u, job: job, table: table{checks: true, head: []string{"MADE", "SIZE", "FILE"}}}
}

func (s *oldScreen) Title() string { return s.job + " › Backups of Snapback 1" }
func (s *oldScreen) Leave() string { return "" }

func (s *oldScreen) Init() (cmd tea.Cmd) {
	s.loading, cmd = load(s.u.tasks, func(ctx context.Context) (engine.Catalog, error) {
		return s.u.m.Eng.List(ctx, engine.Location{Job: s.job})
	})
	return cmd
}

func (s *oldScreen) chosen() (names []string, size, total int64) {
	for i, o := range s.objects {
		total += o.Size
		if s.table.rows[i].checked {
			names, size = append(names, o.Name), size+o.Size
		}
	}
	return names, size, total
}

func (s *oldScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loaded[engine.Catalog]:
		if msg.ID != s.loading {
			return s, nil
		}
		if s.err = msg.Err; s.err != nil {
			return s, nil
		}
		s.objects, s.read = msg.Value.V1, true
		var rows []row
		for _, o := range s.objects {
			rows = append(rows, row{id: o.Name, cells: []string{when(o.ModTime, s.u.now()), engine.SizeText(o.Size), clean(o.Name)}})
		}
		s.table.set(rows)
	case tea.KeyPressMsg:
		k := msg.String()
		if s.table.key(k) || s.table.toggle(k) || k != "enter" || !s.read {
			return s, nil
		}
		names, size, _ := s.chosen()
		if len(names) == 0 {
			return s, tell("Select with the space key first.")
		}
		return s, ask(fmt.Sprintf("Delete %s of Snapback 1 (%s)? They cannot be brought back.", plural(len(names), "backup"), engine.SizeText(size)), "Delete",
			replace(newRun(s.u, s.Title(), "", func(ctx context.Context) (outcome, error) {
				if err := s.u.m.Eng.DeleteV1(ctx, s.job, names); err != nil {
					return outcome{}, err
				}
				return outcome{Lines: []string{good(plural(len(names), "backup") + " of Snapback 1 were deleted, " + engine.SizeText(size) + " freed")}}, nil
			})))
	}
	return s, nil
}

func (s *oldScreen) Keys() []key.Binding {
	return []key.Binding{bind("space", "Select"), bind("ctrl+a", "All"), bind("enter", "Delete"), bind("esc", "Back")}
}

func (s *oldScreen) View(width, height int) string {
	switch {
	case s.err != nil:
		return "\n" + wrap(bad(s.u.text(s.err)), width, "   ")
	case !s.read:
		return "\n   Reading the backup list…"
	case len(s.objects) == 0:
		return "\n   There are none."
	}
	names, size, total := s.chosen()
	return s.table.view(width, height-2) + "\n\n" + faint.Render(fmt.Sprintf("   %d of %d selected, %s of %s", len(names), len(s.objects), engine.SizeText(size), engine.SizeText(total)))
}
