package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/manifest"
)

const allFiles = "/"

// restoreStart finds the backup to restore: the one with this ID, or the one the person chooses.
type restoreStart struct {
	u       *env
	at      engine.Location
	id      string
	catalog engine.Catalog
	table   table
	loading int
	read    bool
	err     error
}

func newRestore(u *env, l engine.Location, id string) screen {
	return &restoreStart{u: u, at: l, id: id, table: table{head: []string{"MADE", "SIZE", "STATE", "HOLDS"}}}
}

func (s *restoreStart) Title() string { return s.at.Job + " › Restore" }
func (s *restoreStart) Leave() string { return "" }

func (s *restoreStart) Init() (cmd tea.Cmd) {
	if s.read {
		return nil
	}
	s.loading, cmd = load(s.u.tasks, func(ctx context.Context) (engine.Catalog, error) { return s.u.m.Eng.List(ctx, s.at) })
	return cmd
}

func (s *restoreStart) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case loaded[engine.Catalog]:
		if msg.ID != s.loading {
			return s, nil
		}
		if s.err = msg.Err; s.err != nil {
			return s, nil
		}
		s.catalog, s.read = msg.Value, true
		if s.id != "" {
			return s, replace(s.form(s.id))
		}
		s.show()
	case tea.KeyPressMsg:
		k := msg.String()
		switch r := s.table.selected(); {
		case s.table.key(k):
		case k == "f":
			return s, push(newRestoreFile(s.u, s.at))
		case k == "enter" && r != nil:
			return s, push(s.form(r.id))
		}
	}
	return s, nil
}

func (s *restoreStart) show() {
	var rows []row
	newest := -1
	for _, e := range s.catalog.Entries {
		if e.Broken != "" {
			continue
		}
		if newest < 0 && e.Result == manifest.Complete {
			newest = len(rows)
		}
		rows = append(rows, row{id: e.ID, cells: []string{when(e.Started, s.u.now()), engine.SizeText(e.Size), entryState(e), holds(e.Manifest)}})
	}
	for _, o := range s.catalog.V1 {
		rows = append(rows, row{id: o.Name, cells: []string{when(o.ModTime, s.u.now()), engine.SizeText(o.Size), faint.Render("v1"), clean(o.Name)}})
	}
	s.table.set(rows)
	s.table.at = max(newest, 0)
}

func (s *restoreStart) Keys() []key.Binding {
	var out []key.Binding
	if s.table.selected() != nil {
		out = append(out, bind("enter", "Choose"))
	}
	return append(out, bind("f", "From a file on this server"), bind("esc", "Back"))
}

func (s *restoreStart) View(width, height int) string {
	switch {
	case s.err != nil:
		return "\n" + wrap(bad(s.u.text(s.err)), width, "   ")
	case !s.read || s.id != "":
		return "\n   Reading the backup list…"
	case len(s.table.rows) == 0:
		return "\n   No backups yet."
	}
	return "\n   " + bold.Render("Which backup?") + "\n\n" + s.table.view(width, height-3)
}

func (s *restoreStart) form(id string) screen {
	r := &restore{u: s.u, title: s.Title(), req: engine.RestoreRequest{Location: s.at, ID: id}}
	if i := slices.IndexFunc(s.catalog.Entries, func(e engine.Entry) bool { return e.ID == id }); i >= 0 {
		r.databases, r.files = s.catalog.Entries[i].Databases, s.catalog.Entries[i].Files
		return r.form()
	}
	// What a v1 ZIP holds is only known after the download, so the databases of its job are offered.
	c, _, _, _ := s.u.m.Settings()
	r.files = []manifest.Item{{Name: allFiles}}
	for _, source := range c.Jobs[s.at.Job].Sources {
		for _, name := range source.Databases {
			r.databases = append(r.databases, manifest.Item{Name: name})
		}
	}
	return r.form()
}

// newRestoreFile restores from a backup file on this server. It works without any settings.
func newRestoreFile(u *env, at engine.Location) screen {
	r := &restore{u: u, title: "Restore from a file", req: engine.RestoreRequest{Location: at}}
	v := &struct{ Path, Key string }{}
	locked := false
	open := func(req engine.RestoreRequest) job {
		return func(ctx context.Context) (func(), error) {
			items, err := u.m.Eng.Contents(ctx, req)
			if errors.Is(err, engine.ErrNeedKey) || req.Opener == nil && errors.Is(err, crypt.ErrWrongKey) {
				return func() { locked = true }, nil
			}
			return func() { r.req, r.databases, r.files = req, items, []manifest.Item{{Name: allFiles}} }, err
		}
	}
	return newForm(u, r.title, v, []page{
		{busy: "Reading…", fields: one(func() huh.Field {
			return input("Backup file", "its full path; the name ends with .tar.zst.age or .zip", &v.Path, required("the path"))
		}), check: func() job {
			locked = false
			req := r.req
			path, err := folderPath(v.Path)
			req.LocalFile, req.Opener = path, nil
			if err == nil {
				_, err = os.Stat(path)
			}
			if err != nil {
				return only(func(context.Context) error { return err })
			}
			return open(req)
		}},
		{skip: func() bool { return !locked }, busy: "Reading…", forget: &v.Key, fields: func() []huh.Field { return keyFields(&v.Key) }, check: func() job {
			req := r.req
			req.LocalFile, _ = folderPath(v.Path)
			if err := unlock(u, &req, v.Key); err != nil {
				return only(func(context.Context) error { return err })
			}
			return open(req)
		}},
	}, func() tea.Cmd { return replace(r.form()) })
}

func keyFields(value *string) []huh.Field {
	return []huh.Field{secret("Password or private key", "or the full path of a file that holds the key", value, required("it"))}
}

func unlock(u *env, req *engine.RestoreRequest, text string) error {
	text = strings.TrimSpace(text)
	if info, err := os.Stat(text); strings.HasPrefix(text, "/") && err == nil && info.Mode().IsRegular() && info.Size() < 1<<16 {
		b, err := os.ReadFile(text)
		if err != nil {
			return err
		}
		text = strings.TrimSpace(string(b))
	}
	u.m.Eng.Redactor.Add(text)
	o, err := manage.Unlock(text)
	req.Opener, req.ZipPassword = &o, text
	return err
}

// restore collects what to restore and where to.
type restore struct {
	u                *env
	title            string
	req              engine.RestoreRequest
	databases, files []manifest.Item

	v        restoreValues
	mine     map[string][]string // databases on the job's own server, by source
	theirs   map[string][]string // the same, on the server entered for this restore
	named    bool                // the suggested names are for that other server
	saved    bool                // the job's own connection can be used
	probeErr error
	other    *dbdump.Conn // the server entered for this restore
}

type restoreValues struct {
	Picked                     []string
	How, HowThere              string
	Each, Names, Typed         []string // one for each database
	Server                     dbKind
	Host, Port, User, Password string
	FilesTo, Dir, DumpDir      string
}

func (r *restore) form() screen {
	n := len(r.databases)
	r.v = restoreValues{How: "new", HowThere: "new", Each: make([]string, n), Names: make([]string, n), Typed: make([]string, n), Host: "localhost",
		FilesTo: "folder"}
	for i := range r.databases {
		r.v.Picked, r.v.Each[i] = append(r.v.Picked, "d"+strconv.Itoa(i)), "new"
	}
	r.v.Server.set("mysql", "")
	if n > 0 && r.kind(0) != "" {
		r.v.Server.set(r.kind(0), "")
	}
	if n == 0 {
		for i := range r.files {
			r.v.Picked = append(r.v.Picked, "f"+strconv.Itoa(i))
		}
	}
	dir, _ := os.Getwd()
	name := "restored"
	if r.req.Location.Job != "" {
		name += "-" + r.req.Location.Job
	}
	r.v.Dir = filepath.Join(dir, name)
	r.v.DumpDir = r.v.Dir + "-databases"
	return newForm(r.u, r.title, &r.v, r.pages(), func() tea.Cmd { r.fill(); return replace(r.run()) })
}

// kind is the type of a database in the backup. Backups before 2.2 do not name it, but its job may still be here.
func (r *restore) kind(i int) string {
	if r.databases[i].Type != "" {
		return r.databases[i].Type
	}
	c, _, _, _ := r.u.m.Settings()
	for _, s := range c.Jobs[r.req.Location.Job].Sources {
		if s.Name == r.databases[i].Source && !s.IsFiles() {
			return s.Type
		}
	}
	return ""
}

// whole tells of a database that has no name of its own, so it can only replace the present one.
func (r *restore) whole(i int) bool { return r.kind(i) == "redis" }

func (r *restore) toFiles() bool { return r.v.How == "file" }

func (r *restore) label(i int) string {
	d := r.databases[i]
	if slices.ContainsFunc(r.databases, func(o manifest.Item) bool { return o.Name == d.Name && o.Source != d.Source }) {
		return clean(d.Name) + " (" + clean(d.Source) + ")"
	}
	return clean(d.Name)
}

// picked returns the chosen databases or files by their index.
func (r *restore) picked(kind string) (out []int) {
	for _, p := range r.v.Picked {
		if rest, ok := strings.CutPrefix(p, kind); ok {
			out = append(out, toInt(rest))
		}
	}
	slices.Sort(out)
	return out
}

func (r *restore) elsewhere() bool { return r.v.How == "other" }

func (r *restore) replaces(i int) bool {
	how := r.v.How
	if r.elsewhere() {
		how = r.v.HowThere
	}
	return how == "replace" || how == "each" && r.v.Each[i] == "replace"
}

func (r *restore) present() map[string][]string {
	if r.elsewhere() {
		return r.theirs
	}
	return r.mine
}

func (r *restore) exists(i int, name string) bool {
	return slices.Contains(r.present()[r.databases[i].Source], name)
}

// overwritten are the databases that lose what they hold now.
func (r *restore) overwritten() (out []int) {
	if r.toFiles() {
		return nil
	}
	for _, i := range r.picked("d") {
		if r.replaces(i) && r.exists(i, r.databases[i].Name) {
			out = append(out, i)
		}
	}
	return out
}

func (r *restore) renamed() (out []int) {
	if r.toFiles() {
		return nil
	}
	for _, i := range r.picked("d") {
		if !r.replaces(i) {
			out = append(out, i)
		}
	}
	return out
}

// probe asks the servers of the chosen databases what they hold.
func (r *restore) probe(ctx context.Context, conn func(source string) (dbdump.Conn, error), sources []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, source := range sources {
		if _, ok := out[source]; ok {
			continue
		}
		c, err := conn(source)
		if err != nil {
			return nil, err
		}
		if out[source], err = r.u.m.Databases(ctx, c); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *restore) sources() (out []string) {
	for _, i := range r.picked("d") {
		out = append(out, r.databases[i].Source)
	}
	return out
}

// suggest gives each database a name that is free.
func (r *restore) suggest() {
	r.named = r.elsewhere()
	taken := map[string]bool{}
	for _, names := range r.present() {
		for _, n := range names {
			taken[n] = true
		}
	}
	how := &r.v.How
	if r.elsewhere() {
		how = &r.v.HowThere
	}
	for _, i := range r.picked("d") {
		if r.whole(i) {
			r.v.Each[i] = "replace"
			if *how == "new" {
				*how = "replace"
			}
		}
		name, ext := r.databases[i].Name, ""
		if strings.HasPrefix(name, "/") {
			ext = filepath.Ext(name)
		}
		base := strings.TrimSuffix(name, ext)
		if taken[name] {
			base += "_restored"
			name = base + ext
		}
		for n := 2; taken[name]; n++ {
			name = base + "_" + strconv.Itoa(n) + ext
		}
		taken[name] = true
		r.v.Names[i] = name
	}
}

func (r *restore) pages() []page {
	v := &r.v
	noDB := func() bool { return len(r.picked("d")) == 0 }
	noFiles := func() bool { return len(r.picked("f")) == 0 }
	how := func(value *string, here bool) func() []huh.Field {
		return one(func() huh.Field {
			var options []huh.Option[string]
			present := r.theirs
			if here {
				present = r.mine
			}
			found := slices.ContainsFunc(r.picked("d"), func(i int) bool { return slices.Contains(present[r.databases[i].Source], r.databases[i].Name) })
			if here && !r.saved {
				return pick("How?", "", value, huh.NewOption("On a database server…", "other"), saveAsFile)
			}
			if (!here || r.probeErr == nil) && !slices.ContainsFunc(r.picked("d"), r.whole) {
				options = append(options, huh.NewOption("As new databases; nothing is replaced", "new"))
			}
			if found {
				options = append(options, huh.NewOption("Replace the present databases", "replace"))
			}
			if found && len(r.picked("d")) > 1 {
				options = append(options, huh.NewOption("Decide for each database", "each"))
			}
			if here {
				options = append(options, huh.NewOption("On another database server…", "other"), saveAsFile)
			}
			return pick("How?", "", value, options...)
		})
	}
	return []page{
		{busy: "Connecting to the database server…", fields: one(func() huh.Field {
			var options []huh.Option[string]
			for i, d := range r.databases {
				options = append(options, huh.NewOption(cut(r.label(i), 50)+sizeNote(d.Size), "d"+strconv.Itoa(i)))
			}
			for i, f := range r.files {
				name := clean(f.Name)
				if f.Name == allFiles {
					name = "all files in this backup"
				}
				options = append(options, huh.NewOption(cut(name, 50)+sizeNote(f.Size), "f"+strconv.Itoa(i)))
			}
			return chooseMany("What should be restored?", &v.Picked, options)
		}), check: r.probeSaved},
		{skip: noDB, fields: how(&v.How, true), check: r.backHere, info: func() string {
			if !r.saved {
				return "This server has no connection for these databases."
			}
			if r.probeErr != nil {
				return bad(r.u.text(r.probeErr))
			}
			return "Into " + r.server()
		}},
		{title: "Databases", skip: func() bool { return noDB() || !r.toFiles() }, fields: one(func() huh.Field {
			return input("Folder", "each database becomes a file in it, not encrypted", &v.DumpDir, required("the folder"))
		})},
		v.Server.page(r.u, func() bool { return noDB() || !r.elsewhere() }),
		v.Server.containerPage(func() bool { return noDB() || !r.elsewhere() }, func(c dbdump.Container) { v.User, v.Password = c.User, c.Password }),
		clientPage(r.u, &v.Server.Client, func() bool { return noDB() || !r.elsewhere() }),
		{title: "Database server", skip: func() bool { return noDB() || !r.elsewhere() }, busy: "Connecting…", check: r.probeOther, info: func() string {
			return strings.TrimSpace(v.Server.info() + "\nIt is used only for this restore, and not saved.")
		}, fields: func() []huh.Field {
			return v.Server.fields(&v.Host, &v.Port, &v.User, &v.Password, "empty when the account has none")
		}},
		{skip: func() bool { return noDB() || !r.elsewhere() }, fields: how(&v.HowThere, false)},
		{skip: func() bool { return noDB() || !r.each() }, fields: func() []huh.Field {
			var out []huh.Field
			for _, i := range r.picked("d") {
				var options []huh.Option[string]
				if !r.whole(i) {
					options = append(options, huh.NewOption("As a new database", "new"))
				}
				if r.exists(i, r.databases[i].Name) {
					options = append(options, huh.NewOption("Replace the present one", "replace"))
				}
				out = append(out, pick(r.label(i), "", &v.Each[i], options...))
			}
			return out
		}},
		{skip: func() bool { return len(r.renamed()) == 0 }, fields: func() []huh.Field {
			var out []huh.Field
			for _, i := range r.renamed() {
				out = append(out, input("Restore "+r.label(i)+" as", "", &v.Names[i], func(s string) error { return r.newDatabase(i, s) }))
			}
			return out
		}},
		{skip: func() bool { return len(r.overwritten()) == 0 }, info: func() string {
			var names []string
			for _, i := range r.overwritten() {
				names = append(names, r.label(i))
			}
			return warn(strings.Join(names, ", ") + " will be replaced and connected users are disconnected. " + r.stops() + "A copy of the present data is kept on this server for 7 days.")
		}, fields: func() []huh.Field {
			var out []huh.Field
			for _, i := range r.overwritten() {
				out = append(out, typeField(filepath.Base(r.databases[i].Name), &v.Typed[i]))
			}
			return out
		}},
		{skip: noFiles, fields: one(func() huh.Field {
			return pick("Where should the files go?", "", &v.FilesTo, huh.NewOption("Into a folder of their own", "folder"), huh.NewOption("Back to their original place", "place"))
		}), warn: func() string {
			if v.FilesTo == "folder" {
				return ""
			}
			return "In the original place, files with the same name are replaced. Go on?"
		}},
		{skip: func() bool { return noFiles() || v.FilesTo != "folder" }, fields: one(func() huh.Field {
			return input("Folder", "the files are put below it, with their full original path", &v.Dir, required("the folder"))
		})},
		{title: "Review", info: r.review, fields: one(func() huh.Field { return huh.NewNote().Title("Start the restore?").Next(true).NextLabel("Start") })},
	}
}

var saveAsFile = huh.NewOption("As files; nothing is loaded into a server", "file")

// stops says what else happens to these kinds of databases.
func (r *restore) stops() string {
	text := ""
	for _, i := range r.overwritten() {
		switch {
		case r.whole(i):
			return "Redis is stopped for a moment. "
		case r.kind(i) == "sqlite":
			text = "Stop the programs that use the file first. "
		}
	}
	return text
}

func sizeNote(n int64) string {
	if n == 0 {
		return ""
	}
	return " (" + engine.SizeText(n) + ")"
}

func (r *restore) each() bool {
	if r.elsewhere() {
		return r.v.HowThere == "each"
	}
	return r.v.How == "each"
}

func (r *restore) newDatabase(i int, name string) error {
	name = strings.TrimSpace(name)
	kind := r.kind(i)
	if r.elsewhere() {
		kind = r.v.Server.Type
	}
	switch {
	case name == "":
		return errors.New("the name is empty")
	case kind == "sqlite" && fullPath(name) != nil:
		return fullPath(name)
	case r.exists(i, name):
		return errors.New(clean(name) + " exists already; choose another name, or go back to replace it")
	}
	for _, o := range r.renamed() {
		if o != i && strings.TrimSpace(r.v.Names[o]) == name {
			return errors.New("two databases cannot have the same name")
		}
	}
	return nil
}

// probeSaved looks at the job's own database server. Another one can be chosen when it does not answer.
func (r *restore) probeSaved() job {
	sources, at := r.sources(), r.req.Location.Job
	if len(sources) == 0 {
		return only(func(context.Context) error { return nil })
	}
	return func(ctx context.Context) (func(), error) {
		_, err := r.u.m.Eng.Connection(at, sources[0])
		if err != nil {
			return func() {
				r.saved = false
				if !r.toFiles() {
					r.v.How = "other"
				}
			}, nil
		}
		present, err := r.probe(ctx, func(source string) (dbdump.Conn, error) { return r.u.m.Eng.Connection(at, source) }, sources)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return func() {
			if !r.saved && r.v.How == "other" {
				r.v.How = "new"
			}
			r.saved, r.probeErr, r.mine, r.other = true, err, present, nil
			r.suggest()
		}, nil
	}
}

// backHere replaces the names that were suggested for another server.
func (r *restore) backHere() job {
	return func(context.Context) (func(), error) {
		return func() {
			if r.named && !r.elsewhere() {
				r.suggest()
			}
		}, nil
	}
}

func (r *restore) probeOther() job {
	v, sources := r.v, r.sources()
	conn := v.Server.conn(v.Host, v.Port, v.User, v.Password)
	for _, i := range r.picked("d") {
		conn.Known = append(conn.Known, r.databases[i].Name)
	}
	return func(ctx context.Context) (func(), error) {
		present, err := r.probe(ctx, func(string) (dbdump.Conn, error) { return conn, nil }, sources)
		return func() {
			r.theirs, r.other = present, &conn
			r.suggest()
		}, err
	}
}

func (r *restore) server() string {
	conn := dbdump.Conn{}
	if r.other != nil && r.elsewhere() {
		conn = *r.other
	} else if s := r.sources(); len(s) > 0 {
		conn, _ = r.u.m.Eng.Connection(r.req.Location.Job, s[0])
	}
	switch {
	case conn.Type == "sqlite":
		return "SQLite files on this server"
	case conn.Container != "":
		return clean(conn.Type + " in container " + conn.Container)
	}
	return clean(conn.Type + " at " + conn.Host + conn.Socket)
}

// fill writes the answers into the request.
func (r *restore) fill() {
	r.req.Databases, r.req.Files, r.req.Dir, r.req.InPlace = nil, nil, "", false
	for _, i := range r.picked("d") {
		t := engine.DBTarget{Source: r.databases[i].Source, Database: r.databases[i].Name, As: strings.TrimSpace(r.v.Names[i])}
		if r.replaces(i) {
			t.As, t.Overwrite = t.Database, r.exists(i, t.Database)
		}
		if r.elsewhere() {
			t.Conn = r.other
		}
		if r.toFiles() {
			t = engine.DBTarget{Source: t.Source, Database: t.Database, As: t.Database}
			t.Folder, _ = folderPath(r.v.DumpDir)
		}
		r.req.Databases = append(r.req.Databases, t)
	}
	for _, i := range r.picked("f") {
		r.req.Files = append(r.req.Files, r.files[i].Name)
	}
	if len(r.req.Files) > 0 {
		if r.req.InPlace = r.v.FilesTo == "place"; !r.req.InPlace {
			r.req.Dir, _ = folderPath(r.v.Dir)
		}
	}
}

func (r *restore) review() string {
	r.fill()
	from := r.req.ID
	if r.req.LocalFile != "" {
		from = r.req.LocalFile
	}
	out := []string{faint.Render(pad("From", 10)) + clean(from)}
	if len(r.req.Databases) > 0 && !r.toFiles() {
		out = append(out, faint.Render(pad("Into", 10))+r.server())
	}
	for _, t := range r.req.Databases {
		what := clean(t.Database) + " as " + clean(t.As)
		if t.Folder != "" {
			what = clean(t.Database) + " as a file in " + clean(t.Folder)
		}
		if t.Overwrite {
			what = clean(t.As) + ", " + yellow.Render("replacing the present data")
		}
		out = append(out, faint.Render(pad("Database", 10))+what)
	}
	for _, f := range r.req.Files {
		to := r.req.Dir
		if r.req.InPlace {
			to = "the original place, " + yellow.Render("replacing files with the same name")
		} else {
			to = clean(to)
		}
		out = append(out, faint.Render(pad("Files", 10))+clean(f)+" to "+to)
	}
	return strings.Join(out, "\n")
}

func (r *restore) run() screen {
	req := r.req
	req.Databases = slices.Clone(req.Databases)
	s := newRun(r.u, r.title, "Stop this restore? A database that is being replaced gets its old data back.", func(ctx context.Context) (outcome, error) {
		res, err := r.u.m.Eng.Restore(ctx, req)
		o := outcome{Warnings: res.Warnings}
		var noSpace []engine.DBTarget
		for _, d := range res.Databases {
			o.Lines = append(o.Lines, r.result(d)...)
			if errors.Is(d.Err, engine.ErrNoSpace) && d.Target.Overwrite && d.SafetyFile == "" {
				noSpace = append(noSpace, d.Target)
			}
		}
		if len(res.Files) > 0 {
			to := req.Dir
			if req.InPlace {
				to = "their original place"
			}
			o.Lines = append(o.Lines, good("files are restored to "+clean(to)))
		} else if len(req.Files) > 0 && len(res.Databases) > 0 && err != nil && ctx.Err() == nil {
			o.Lines = append(o.Lines, bad("files: "+r.u.text(lastOf(err))))
		}
		if len(noSpace) > 0 {
			o.Next = []choice{{"w", "Go on without a safety copy", open(func() screen { return r.withoutSafety(noSpace) })}}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if len(res.Databases) > 0 {
			err = nil // each one says it
		}
		return o, err
	})
	s.after = r.after
	return s
}

// lastOf is the newest of joined errors; files are restored after the databases.
func lastOf(err error) error {
	if j, ok := err.(interface{ Unwrap() []error }); ok && len(j.Unwrap()) > 0 {
		return j.Unwrap()[len(j.Unwrap())-1]
	}
	return err
}

func (r *restore) result(d engine.DBResult) []string {
	name := clean(d.Target.Database)
	if d.Target.As != d.Target.Database {
		name += " as " + clean(d.Target.As)
	}
	if d.Err != nil {
		return []string{bad(name + ": " + r.u.text(d.Err))}
	}
	if d.File != "" {
		return []string{good(clean(d.Target.Database) + " is in " + clean(d.File))}
	}
	out := []string{good(strings.Replace(name, " as ", " is restored as ", 1))}
	if d.Target.As == d.Target.Database {
		out[0] = good(name + " is restored")
	}
	if d.SafetyFile != "" {
		out = append(out, "  The data it replaced is kept for 7 days in "+clean(d.SafetyFile))
	}
	return out
}

func (r *restore) withoutSafety(targets []engine.DBTarget) screen {
	var names []string
	for _, t := range targets {
		names = append(names, t.As)
	}
	return typeNames(r.u, r.title, "Without a safety copy the old data is lost, also when the restore fails.", names, func() tea.Cmd {
		r.req.Databases, r.req.Files, r.req.NoSafety = targets, nil, true
		return replace(r.run())
	})
}

// after asks for what the restore needs, and starts it again.
func (r *restore) after(err error) tea.Cmd {
	var admin *engine.NeedAdminError
	var roles *engine.MissingRolesError
	switch {
	case errors.Is(err, engine.ErrNeedKey), errors.Is(err, crypt.ErrWrongKey):
		return replace(r.askKey(err))
	case errors.As(err, &admin):
		return replace(r.askAdmin(err))
	case errors.As(err, &roles) && !r.req.CreateRoles:
		return ask(r.u.text(err)+". Create them, without login?", "Create them", func() tea.Msg {
			r.req.CreateRoles = true
			return replaceMsg{r.run()}
		})
	}
	return nil
}

func (r *restore) askKey(why error) screen {
	var typed string
	return newForm(r.u, r.title, new(string), []page{{info: func() string { return warn(r.u.text(why)) }, forget: &typed, fields: func() []huh.Field { return keyFields(&typed) },
		check: func() job {
			req := r.req
			err := unlock(r.u, &req, typed)
			return func(context.Context) (func(), error) { return func() { r.req = req }, err }
		}}}, func() tea.Cmd { return replace(r.run()) })
}

func (r *restore) askAdmin(why error) screen {
	v := &struct{ User, Password string }{}
	return newForm(r.u, r.title, v, []page{{info: func() string { return warn(r.u.text(why)) + "\nIt is used only for this restore, and not saved." }, fields: func() []huh.Field {
		return []huh.Field{input("Admin user", "", &v.User, required("the user")), secret("Password", "", &v.Password, nil)}
	}, check: func() job {
		targets, user, password := slices.Clone(r.req.Databases), strings.TrimSpace(v.User), v.Password
		return func(context.Context) (func(), error) {
			for i, t := range targets {
				conn := dbdump.Conn{}
				if t.Conn != nil {
					conn = *t.Conn
				} else {
					var err error
					if conn, err = r.u.m.Eng.Connection(r.req.Location.Job, t.Source); err != nil {
						return nil, err
					}
				}
				conn.User, conn.Password = user, password
				targets[i].Conn = &conn
			}
			return func() { r.req.Databases = targets }, nil
		}
	}}}, func() tea.Cmd { return replace(r.run()) })
}
