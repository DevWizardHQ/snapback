package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/storage"
	"github.com/DevWizardHQ/snapback/internal/v1"
)

// firstScreens is what the UI starts with. With next, it goes on where the setup stopped.
func firstScreens(u *env, next bool) []screen {
	c, _, _, err := u.m.Settings()
	if errors.Is(err, config.ErrNoConfig) || err == nil && c.Server.Name == "" {
		return []screen{newWelcome(u)}
	}
	out := []screen{newDashboard(u)}
	switch {
	case err != nil || !next:
	case len(c.Destinations) == 0:
		out = append(out, newDestination(u, "", func(string) tea.Cmd { return goOn() }))
	case len(c.Jobs) == 0:
		out = append(out, newJobForm(u, ""))
	}
	return out
}

// goOn starts again with the first step of the setup that is not done.
func goOn() tea.Cmd { return func() tea.Msg { return homeMsg{next: true} } }

// welcome asks what this server is, as long as it has no settings.
type welcome struct {
	list
	v1      *manage.V1
	missing []manage.Tool
	loading int
	looking int
}

func newWelcome(u *env) screen {
	w := &welcome{}
	w.list = list{u: u, title: "Welcome", rows: func(config.Config) []row {
		var out []row
		if w.v1 != nil {
			out = append(out, row{id: "v1", cells: []string{"Take over from Snapback 1", faint.Render("its settings were found on this server")}})
		}
		return append(out,
			row{id: "new", cells: []string{"Set up this server", faint.Render("name, storage, first job, first backup")}},
			row{id: "lost", cells: []string{"Restore from a server that is gone", faint.Render("its backups are still in storage")}},
			row{id: "import", cells: []string{"Load an exported settings file", ""}})
	}, actions: []action{
		{"enter", "Choose", true, func(id string) tea.Cmd {
			switch id {
			case "v1":
				return push(newTakeOver(u, w.v1))
			case "new":
				return push(newServerName(u, func(string) tea.Cmd { return goOn() }))
			case "lost":
				return push(newOthers(u))
			}
			return push(newImport(u))
		}},
		{"i", "Install", false, func(string) tea.Cmd { return install(w.missing, func(err error) tea.Msg { return installedMsg{err} }) }},
		{"c", "Check again", false, func(string) tea.Cmd { return w.look() }},
		{"q", "Quit", false, nil},
	}}
	return w
}

func (w *welcome) Init() (cmd tea.Cmd) {
	if c, _, _, err := w.u.m.Settings(); err == nil && c.Server.Name != "" {
		return goOn()
	}
	w.loading, cmd = load(w.u.tasks, func(ctx context.Context) (*manage.V1, error) { return w.u.m.FindV1(ctx, "") })
	return tea.Batch(w.list.Init(), w.look(), cmd)
}

func (w *welcome) look() (cmd tea.Cmd) {
	w.looking, cmd = load(w.u.tasks, func(ctx context.Context) ([]manage.Tool, error) { return w.u.m.MissingTools(ctx), nil })
	return cmd
}

func (w *welcome) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loaded[[]manage.Tool]:
		if msg.ID == w.looking && msg.Err == nil {
			w.missing = msg.Value
		}
		return w, nil
	case installedMsg:
		if msg.err != nil {
			return w, tea.Batch(w.look(), tell("The installation did not work: "+w.u.text(msg.err)))
		}
		return w, w.look()
	}
	if found, ok := msg.(loaded[*manage.V1]); ok {
		if found.ID == w.loading && found.Err != nil {
			return w, tell("The settings of Snapback 1 could not be read: " + w.u.text(found.Err))
		}
		if found.ID == w.loading && found.Value != nil {
			w.v1 = found.Value
			_ = w.list.Init()
			w.table.at = 0
		}
		return w, nil
	}
	_, cmd := w.list.Update(msg)
	return w, cmd
}

func (w *welcome) Keys() []key.Binding {
	keys := w.list.Keys()[:len(w.actions)]
	return slices.DeleteFunc(keys, func(k key.Binding) bool { return k.Help().Key == "i" && installCommand(w.missing) == "" })
}

func (w *welcome) View(width, height int) string {
	out := []string{"", "   " + bold.Render("What is this server?")}
	var bottom []string
	for _, m := range w.missing {
		bottom = append(bottom, wrap(warn(clean(m.Problem)), width, "   "))
		if m.Command != "" {
			bottom = append(bottom, wrap(faint.Render(clean(m.Command)), width, "     "))
		}
	}
	if len(bottom) > 0 {
		bottom = append([]string{""}, bottom...)
	}
	text := strings.Join(bottom, "\n")
	out = append(out, w.list.View(width, height-2-strings.Count(text, "\n")))
	return strings.Join(append(out, text), "\n")
}

const newFolder = "The server gets a new, empty backup folder. Its earlier backups stay in the old folder, and are no longer listed or pruned. Go on?"

// newServerName gives this server a name, and with it a new backup folder.
func newServerName(u *env, done func(folder string) tea.Cmd) screen {
	c, _, _, _ := u.m.Settings()
	named := c.Server.Name != ""
	name, folder := c.Server.Name, ""
	if !named {
		name = manage.HostName()
	}
	return newForm(u, "Server name", &name, []page{{fields: one(func() huh.Field {
		return input("Name of this server", "its backups go to a folder with this name", &name, newName(func(string) bool { return false }))
	}), warn: func() string {
		if named {
			return newFolder
		}
		return ""
	}, check: func() job {
		name := name
		return func(context.Context) (func(), error) {
			got, err := u.m.SetServer(func(c *config.Config) error { return engine.SetupIdentity(c, name) })
			return func() { folder = got }, err
		}
	}}}, func() tea.Cmd { return done(folder) })
}

// newServer shows who this server is in storage.
func newServer(u *env) screen {
	p := &pager{title: "Server"}
	set := func(done string, f func(*config.Config) error) tea.Cmd {
		return act(u, "Saving…", func(context.Context) (string, error) {
			folder, err := u.m.SetServer(f)
			return done + folder, err
		}, nil)
	}
	rename := choice{"r", "Rename", push(newServerName(u, func(string) tea.Cmd { return pop() }))}
	p.read = func() []string {
		c, _, _, err := u.m.Settings()
		if err != nil {
			return []string{bad(u.text(err))}
		}
		p.choices = []choice{rename}
		folder := storage.ServerDir(c.Server)
		out := []string{faint.Render(pad("Name", 16)) + clean(c.Server.Name), faint.Render(pad("Backup folder", 16)) + clean(folder)}
		if !u.m.Eng.IdentityChanged(c) {
			return out
		}
		p.choices = []choice{
			{"c", "It is a copy", ask(newFolder, "Yes", set("This server is now ", func(c *config.Config) error { return engine.SetupIdentity(c, c.Server.Name) }))},
			{"m", "It moved", ask("Is the machine that was "+folder+" gone for good? Two servers with one folder would delete each other's backups.", "It is gone",
				set("This server is ", func(c *config.Config) error { engine.KeepIdentity(c); return nil }))},
			rename,
		}
		return append(out, "", warn("This is another machine than the one Snapback was set up on, so nothing is pruned. Is it a copy of a server that still runs, or did the server move here?"))
	}
	return p
}

// others lists the backups of every server in one destination.
type others struct {
	u           *env
	destination string
	table       table
	at          []engine.Location
	loading     int
	read        bool
	err         error
	restored    string // the server whose restore was opened
	changes     int
}

func newOthers(u *env) screen {
	c, _, _, _ := u.m.Settings()
	names := manage.Sorted(c.Destinations)
	open := func(name string) screen {
		return &others{u: u, destination: name, table: table{head: []string{"SERVER", "JOB"}}}
	}
	switch len(names) {
	case 0:
		return newDestination(u, "", func(name string) tea.Cmd { return replace(open(name)) })
	case 1:
		return open(names[0])
	}
	return &list{u: u, title: "Backups of other servers", rows: func(config.Config) []row {
		var out []row
		for _, n := range names {
			out = append(out, row{id: n, cells: []string{n, faint.Render(clean(c.Destinations[n].Bucket))}})
		}
		return out
	}, actions: []action{{"enter", "Open", true, func(id string) tea.Cmd { return push(open(id)) }}}}
}

func (s *others) Title() string { return "Servers in " + s.destination }
func (s *others) Leave() string { return "" }

func (s *others) Init() (cmd tea.Cmd) {
	if s.restored != "" && s.changes != s.u.changes {
		server := s.restored
		s.restored = ""
		if c, _, _, err := s.u.m.Settings(); err == nil && c.Server.Name == "" {
			return s.adopt(server)
		}
	}
	if s.read {
		return nil
	}
	s.loading, cmd = load(s.u.tasks, func(ctx context.Context) ([]engine.Location, error) { return s.u.m.Eng.Browse(ctx, s.destination) })
	return cmd
}

func (s *others) adopt(server string) tea.Cmd {
	c, _, _, err := s.u.m.Settings()
	if err != nil || c.Server.Name != "" && storage.ServerDir(c.Server) == server {
		return nil
	}
	set := func(done string, f func(*config.Config) error) tea.Cmd {
		return act(s.u, "Saving…", func(context.Context) (string, error) {
			folder, err := s.u.m.SetServer(f)
			return done + folder, err
		}, goOn())
	}
	text := "Is " + server + " gone for good? Then this server can continue its backups. Two servers with one folder would delete each other's backups."
	no := set("This server is ", func(c *config.Config) error { return engine.SetupIdentity(c, manage.HostName()) })
	if c.Server.Name != "" {
		no = nil
		text += " The earlier backups of this server stay in " + storage.ServerDir(c.Server) + ", and are no longer listed or pruned."
	}
	return func() tea.Msg {
		return question{text: text,
			choices: []choice{
				{"y", "It is gone, continue as it", set("This server continues ", func(c *config.Config) error { return engine.Adopt(c, server) })},
				{"n", "No, use an own folder", no},
			}}
	}
}

func (s *others) selected() *engine.Location {
	if s.table.selected() == nil {
		return nil
	}
	return &s.at[s.table.at]
}

func (s *others) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loaded[[]engine.Location]:
		if msg.ID != s.loading {
			return s, nil
		}
		s.at, s.err, s.read = msg.Value, msg.Err, msg.Err == nil
		var rows []row
		for _, l := range s.at {
			rows = append(rows, row{id: l.Server + "/" + l.Job, cells: []string{clean(l.Server), clean(l.Job)}})
		}
		s.table.set(rows)
	case tea.KeyPressMsg:
		at := s.selected()
		switch k := msg.String(); {
		case s.table.key(k) || at == nil:
		case k == "enter":
			s.restored, s.changes = at.Server, s.u.changes
			return s, push(newRestore(s.u, *at, ""))
		case k == "c":
			return s, s.adopt(at.Server)
		}
	}
	return s, nil
}

func (s *others) Keys() []key.Binding {
	if s.selected() == nil {
		return []key.Binding{bind("esc", "Back")}
	}
	return []key.Binding{bind("enter", "Restore"), bind("c", "Continue as this server"), bind("esc", "Back")}
}

func (s *others) View(width, height int) string {
	switch {
	case s.err != nil:
		return "\n" + wrap(bad(s.u.text(s.err)), width, "   ")
	case !s.read:
		return "\n   Looking for backups…"
	case len(s.at) == 0:
		return "\n   There are no backups in this destination."
	}
	return "\n" + s.table.view(width, height-1)
}

const inCharge = "Snapback 1 stays in charge until you switch."

// newTakeOver imports the settings of v1, tests them, and only then lets the new job run instead.
func newTakeOver(u *env, in *manage.V1) screen {
	v := &struct{ Own, Again string }{}
	j := in.Imported.Job
	if in.Taken {
		c, _, _, _ := u.m.Settings()
		j = c.Jobs[v1.JobName]
	}
	old := j
	f := readJob(u, v1.JobName, j)
	unplanned := in.Found.CronLine != "" && j.Schedule == ""
	if unplanned {
		f.v.Kind = "daily"
	}
	planned := func() bool { return !unplanned }
	n := &notice{}
	save := func() job {
		if unplanned {
			j.Schedule = f.cron()
		}
		job, password := j, v.Own
		return saving(n, func(ctx context.Context) error {
			if in.Taken {
				return u.m.SaveJob(ctx, v1.JobName, manage.JobChange{Job: job, Base: &old}, false)
			}
			next := *in
			next.Imported.Job = job
			return u.m.SaveV1(ctx, &next, password)
		})
	}
	schedule := f.schedule()
	for i := range schedule {
		skip := schedule[i].skip
		schedule[i].skip = func() bool { return planned() || skip != nil && skip() }
	}
	run := func() screen { return newV1Test(u, in, n) }
	if in.Taken && planned() {
		return run()
	}
	pages := []page{
		{skip: func() bool { return in.Taken }, info: func() string { return v1Text(u, in) }, fields: one(func() huh.Field {
			return huh.NewNote().Title("Import these settings?").Next(true).NextLabel("Import")
		})},
		{skip: func() bool { return in.Taken || !in.Imported.NeedsPassword },
			info: func() string {
				return "Snapback 1 had no ZIP password. Every backup is locked now, so choose a password and save it away from this server."
			},
			fields: func() []huh.Field { return ownPassword(&v.Own, &v.Again) }},
	}
	return newForm(u, "Take over from Snapback 1", v, append(pages, schedule...), func() tea.Cmd { return replace(run()) }).saveWith(save)
}

func v1Text(u *env, in *manage.V1) string {
	j := in.Imported.Job
	lines := [][2]string{{"Settings", in.Found.ConfigPath}}
	for _, s := range j.Sources {
		lines = append(lines, [2]string{"Back up", sourceText(s)})
	}
	when := scheduleText(j.Schedule)
	if j.Schedule == "" && in.Found.CronLine != "" {
		when = "asked next"
	}
	lines = append(lines, [2]string{"Where to", in.Imported.Destination.Remote + ":" + in.Imported.Destination.Bucket + "/" + in.Imported.Destination.Path},
		[2]string{"When", when}, [2]string{"Keep", retentionText(j.Retention)})
	var out []string
	for _, l := range lines {
		out = append(out, faint.Render(pad(l[0], 13))+cut(clean(l[1]), 200))
	}
	out = append(out, "")
	for _, w := range in.Imported.Warnings {
		out = append(out, warn(clean(u.m.Eng.Redactor.String(w))))
	}
	return strings.Join(out, "\n")
}

func newV1Test(u *env, in *manage.V1, n *notice) screen {
	return newRun(u, "Take over from Snapback 1", "", func(ctx context.Context) (outcome, error) {
		o, passed := checks(ctx, u, v1.JobName)
		o.Warnings = n.warnings()
		if !passed {
			o.Lines = append(o.Lines, "", warn("The test failed, so Snapback 1 stays in charge. Correct the settings of job "+v1.JobName+", and press e on it."))
			return o, nil
		}
		o.Lines = append(o.Lines, "", inCharge)
		o.Next = []choice{{"s", "Switch now", replace(newRun(u, "Take over from Snapback 1", "", func(ctx context.Context) (outcome, error) {
			beside := u.m.Command() != "snapback"
			old, err := u.m.ActivateV1(ctx, in.Found)
			if err != nil {
				return outcome{}, err
			}
			lines := []string{good("Snapback 2 is in charge: job " + v1.JobName), "  The old settings are kept in " + clean(old)}
			if beside {
				lines = append(lines, "  The command snapback starts this version now.")
			}
			return outcome{Lines: lines,
				Next: []choice{{"b", "Run a backup now", replace(newBackup(u, v1.JobName))}}}, nil
		}))}}
		return o, nil
	})
}

// pendingV1 tells whether v1 still runs instead of this job.
func pendingV1(u *env, s manage.Status) *manage.V1 {
	if s.Job.Enabled || s.Job.V1Prefix == "" {
		return nil
	}
	in, err := u.m.FindV1(context.Background(), "")
	if err != nil {
		return nil
	}
	return in
}

func newExport(u *env) screen {
	dir, _ := os.Getwd()
	v := &struct{ File, Own, Again string }{File: filepath.Join(dir, "snapback-settings.age")}
	return newForm(u, "Export settings", v, []page{{busy: "Saving…", fields: func() []huh.Field {
		return append([]huh.Field{input("File", "it will hold all settings, with their passwords, locked with the password below", &v.File, required("the file"))}, ownPassword(&v.Own, &v.Again)...)
	}, check: func() job {
		file, err := folderPath(v.File)
		password := v.Own
		return only(func(context.Context) error {
			if err != nil {
				return err
			}
			return u.m.Export(file, password)
		})
	}}}, func() tea.Cmd { return tea.Sequence(pop(), tell("The settings are in "+v.File)) })
}

func newImport(u *env) screen {
	_, _, _, err := u.m.Settings()
	fresh := errors.Is(err, config.ErrNoConfig)
	v := &struct{ File, Password string }{}
	var in *manage.Bundle
	var locked bool
	n := &notice{}
	read := func(password string) job {
		file, err := folderPath(v.File)
		return func(context.Context) (func(), error) {
			if err != nil {
				return nil, err
			}
			got, err := u.m.ReadExport(file, password)
			if errors.Is(err, manage.ErrLocked) {
				return func() { locked = true }, nil
			}
			return func() { in = got }, err
		}
	}
	return newForm(u, "Import settings", v, []page{
		{busy: "Reading…", fields: one(func() huh.Field {
			return input("Settings file", "made with: Export settings", &v.File, required("the file"))
		}), check: func() job {
			in, locked = nil, false
			return read("")
		}},
		{skip: func() bool { return !locked }, busy: "Reading…", forget: &v.Password, fields: one(func() huh.Field {
			return secret("Password", "of this settings file", &v.Password, required("the password"))
		}), check: func() job { return read(v.Password) }},
		{title: "Review", busy: "Saving…", info: func() string {
			out := plural(len(in.Jobs), "job") + ", " + plural(len(in.Destinations), "destination") + ", of server " + clean(storage.ServerDir(in.Server))
			if in.Secrets == nil {
				out += "\n\n" + warn("The file holds no passwords or keys. Jobs work only after they are entered again.")
			}
			if list := u.m.NewCommands(in); len(list) > 0 {
				out += "\n\n" + warn("This file brings commands that will run on this server:") + "\n" + cleanLines(strings.Join(list, "\n"))
			}
			return out
		}, fields: one(func() huh.Field { return huh.NewNote().Title("Load these settings?").Next(true).NextLabel("Load") }), warn: func() string {
			switch {
			case fresh && len(u.m.NewCommands(in)) > 0:
				return "The commands of this file will run on this server. Go on?"
			case fresh:
				return ""
			}
			return "All settings of this server are replaced, with its jobs and destinations. Go on?"
		}, check: func() job { return saving(n, func(ctx context.Context) error { return u.m.Load(ctx, in) }) }},
	}, func() tea.Cmd {
		if n.err != nil {
			return n.back(u)
		}
		return tea.Sequence(pop(), tell("The settings are loaded"))
	})
}
