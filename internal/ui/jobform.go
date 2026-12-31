package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/manage"
)

const (
	addOne   = "+"
	noReturn = "Without the password or key nobody can ever open these backups, not even you."
)

// jobValues is what the pages of a job write into.
type jobValues struct {
	Name, What, Source string
	Job                config.Job

	DB                          config.Source
	Server                      dbKind
	DBFiles                     []string // SQLite; the last one is empty
	Host, Port, Password        string
	Which                       string // some or all
	Found                       []string
	Paths, Excludes             []string // the last one is empty, for another entry
	Follow                      bool
	Destination                 string
	Copies                      []string
	Kind, Time, Custom          string
	WeekDay, MonthDay, Every    string
	Encrypt, Own, Again, Public string
	Keep                        [5]string
	KeepAllDays, MaxGB          string
	Minutes                     string
	Apart                       bool // tests run on a server of their own
}

type jobForm struct {
	u     *env
	v     *jobValues
	isNew bool
	known map[string]bool // paths that may be missing
}

func readJob(u *env, name string, j config.Job) *jobForm {
	p := readPlan(j.Schedule)
	v := &jobValues{Name: name, Job: j, What: "database", Kind: p.Kind, Time: fmt.Sprintf("%02d:%02d", p.Hour, p.Minute), Custom: p.Custom,
		WeekDay: "0", MonthDay: "1", Every: "6", Encrypt: j.Encryption.Mode, Paths: []string{""}, Excludes: []string{""}, Which: "some",
		DBFiles: []string{""}, Host: "localhost"}
	v.Server.set("mysql", "")
	v.Minutes = strconv.Itoa(j.Commands.Limit())
	switch p.Kind {
	case "weekly":
		v.WeekDay = strconv.Itoa(p.Day)
	case "monthly":
		v.MonthDay = strconv.Itoa(p.Day)
	case "hours":
		v.Every = strconv.Itoa(p.Every)
	}
	if p.Kind != "daily" && p.Kind != "weekly" && p.Kind != "monthly" {
		v.Time = "02:00"
	}
	if len(j.Destinations) > 0 {
		v.Destination, v.Copies = j.Destinations[0], slices.Clone(j.Destinations[1:])
	}
	r := j.Retention
	for i, n := range []int{r.Last, r.Daily, r.Weekly, r.Monthly, r.Yearly} {
		v.Keep[i] = strconv.Itoa(n)
	}
	if r.KeepAllDays > 0 {
		v.KeepAllDays = strconv.Itoa(r.KeepAllDays)
	}
	if r.MaxSizeMB > 0 {
		v.MaxGB = gigabytes(r.MaxSizeMB)
	}
	return &jobForm{u: u, v: v, known: map[string]bool{"": true}}
}

func (f *jobForm) readSource(s config.Source) {
	v := f.v
	v.Source = s.Name
	if s.IsFiles() {
		v.What = "files"
		v.Paths, v.Excludes, v.Follow = append(slices.Clone(s.Paths), ""), append(slices.Clone(s.Exclude), ""), s.FollowSymlinks
		for _, p := range s.Paths {
			f.known[p] = true
		}
		return
	}
	v.What, v.DB = "database", s
	v.Server.set(s.Type, s.Container)
	v.DB.Databases = slices.Clone(s.Databases)
	if s.Type == "sqlite" {
		v.DBFiles = append(slices.Clone(s.Databases), "")
	}
	if s.Host != "" {
		v.Host = s.Host
	}
	if s.Socket != "" {
		v.Host = s.Socket
	}
	if s.Port > 0 {
		v.Port = strconv.Itoa(s.Port)
	}
	if s.All {
		v.Which = "all"
	}
}

// newJobForm makes a job, or shows the parts of an existing one.
func newJobForm(u *env, name string) screen {
	if name != "" {
		return newJobParts(u, name)
	}
	f := readJob(u, "", config.Job{Enabled: true, Schedule: "0 2 * * *", Retention: config.DefaultRetention(), Encryption: config.Encryption{Mode: "password"}})
	f.isNew = true
	c, _, _, _ := u.m.Settings()
	var text string
	n := &notice{}
	save := func() job {
		ch, secret, err := f.newJob()
		name := f.v.Name
		return func(ctx context.Context) (func(), error) {
			if err != nil {
				return nil, err
			}
			keep, err := saving(n, func(ctx context.Context) error { return u.m.SaveJob(ctx, name, ch, true) })(ctx)
			if err != nil {
				return nil, err
			}
			return func() { keep(); text, f.v.Job, u.made = secret, ch.Job, name }, nil
		}
	}
	pages := slices.Concat([]page{{fields: one(func() huh.Field {
		return input("Name", "for the job, such as shop; it is also the name of its folder in storage", &f.v.Name, newName(func(s string) bool { _, ok := c.Jobs[s]; return ok }))
	})}}, f.source(), f.destination(), f.schedule(), f.encryption(), f.retention(), f.notify(func() bool { return len(c.Notify) == 0 }), []page{{
		title: "Review", busy: "Saving…", check: save, info: f.review, fields: one(func() huh.Field {
			return huh.NewNote().Title("Save this job?").Next(true).NextLabel("Save")
		})}})
	return newForm(u, "New job", f.v, pages, func() tea.Cmd {
		if text != "" {
			return replace(enableAfter(u, f.v.Name, text, f.v.Job.Encryption))
		}
		return replace(newChecks(u, f.v.Name, n.warnings()))
	})
}

func (f *jobForm) database() bool { return f.v.What != "files" }
func (f *jobForm) files() bool    { return f.v.What != "database" }

func not(b func() bool) func() bool { return func() bool { return !b() } }

// source are the pages for what a job backs up.
func (f *jobForm) source() []page {
	v := f.v
	noDB, noFiles := not(f.database), not(f.files)
	noServer := func() bool { return !f.database() || v.Server.is("sqlite") }
	noChoice := func() bool { return noServer() || v.Server.is("redis") }
	return []page{
		{skip: func() bool { return !f.isNew }, fields: one(func() huh.Field {
			options := []huh.Option[string]{huh.NewOption("Databases", "database"), huh.NewOption("Files and folders", "files")}
			if len(v.Job.Sources) == 0 {
				options = append(options, huh.NewOption("Both", "both"))
			}
			return pick("What should be backed up?", "", &v.What, options...)
		})},
		{skip: func() bool { return !f.isNew || len(v.Job.Sources) == 0 }, fields: one(func() huh.Field {
			has := func(s string) bool {
				return slices.ContainsFunc(v.Job.Sources, func(o config.Source) bool { return o.Name == s })
			}
			if v.Source == "" {
				base := map[string]string{"database": "db", "files": "files"}[v.What]
				v.Source = base
				for i := 2; has(v.Source); i++ {
					v.Source = fmt.Sprintf("%s-%d", base, i)
				}
			}
			return input("Name", "for this part of the job", &v.Source, newName(has))
		})},
		v.Server.page(f.u, noDB),
		v.Server.containerPage(noDB, func(c dbdump.Container) { v.DB.User, v.Password = c.User, c.Password }),
		clientPage(f.u, &v.Server.Client, noDB),
		{title: "Database", skip: func() bool { return !f.database() || !v.Server.is("sqlite") }, busy: "Looking…", check: f.connect, fields: func() []huh.Field {
			return entries(&v.DBFiles, "SQLite file", "its full path, such as /srv/app/data.db", func(s string) error {
				if len(entered(v.DBFiles)) == 0 {
					return errors.New("enter at least one")
				}
				return fullPath(s)
			})
		}, again: func() bool { return another(&v.DBFiles) }},
		{title: "Database", skip: noServer, busy: "Connecting…", check: f.connect, info: v.Server.info, fields: func() []huh.Field {
			about := "empty when the account has none"
			if !f.isNew {
				about = "leave empty to keep the saved one"
			}
			return v.Server.fields(&v.Host, &v.Port, &v.DB.User, &v.Password, about)
		}},
		{title: "Database", skip: noChoice, fields: one(func() huh.Field {
			return pick("Which databases?", plural(len(v.Found), "database")+" found", &v.Which, huh.NewOption("Only the ones I choose", "some"),
				huh.NewOption("All, also ones made later", "all"))
		})},
		{title: "Database", skip: func() bool { return noChoice() || v.Which == "all" }, fields: one(func() huh.Field {
			var options []huh.Option[string]
			for _, name := range v.Found {
				options = append(options, huh.NewOption(clean(name), name))
			}
			for _, name := range v.DB.Databases {
				if !slices.Contains(v.Found, name) {
					options = append(options, huh.NewOption(clean(name)+" (not on the server now)", name))
				}
			}
			return chooseMany("Databases", &v.DB.Databases, options)
		})},
		{title: "Files", skip: noFiles, fields: func() []huh.Field {
			return entries(&v.Paths, "Folder or file", "its full path", func(s string) error {
				switch {
				case s != "" && !strings.HasPrefix(s, "/"):
					return errors.New("the full path starts with /")
				case len(entered(v.Paths)) == 0:
					return errors.New("enter at least one")
				}
				return nil
			})
		}, warn: func() string {
			for _, p := range v.Paths {
				if _, err := os.Stat(p); err != nil && !f.known[p] {
					return clean(p) + " does not exist now, or cannot be read. Use it anyway?"
				}
			}
			return ""
		}, again: func() bool {
			for _, p := range v.Paths {
				f.known[p] = true
			}
			return another(&v.Paths)
		}},
		{title: "Files", skip: noFiles, fields: func() []huh.Field {
			return entries(&v.Excludes, "Leave out", "a path or a pattern, such as node_modules or *.log; may stay empty", nil)
		}, again: func() bool { return another(&v.Excludes) }},
		{title: "Files", skip: noFiles, fields: one(func() huh.Field {
			return pickBool("What about links?", &v.Follow, "Save the link itself", "Save what it points to")
		})},
	}
}

// hostOrSocket reads the host field, which also takes the path of a socket.
func hostOrSocket(s string) (host, socket string) {
	if s = strings.TrimSpace(s); strings.HasPrefix(s, "/") {
		return "", s
	}
	return s, ""
}

func pickBool(title string, value *bool, no, yes string) huh.Field {
	return huh.NewSelect[bool]().Title(title).Options(huh.NewOption(no, false), huh.NewOption(yes, true)).Value(value)
}

// entries has one input for each value, and an empty one at the end.
func entries(list *[]string, title, about string, validate func(string) error) []huh.Field {
	var out []huh.Field
	for i := range *list {
		switch {
		case i == 0:
			out = append(out, input(title, about, &(*list)[i], validate))
		case i == len(*list)-1:
			out = append(out, input("Another one", "may stay empty", &(*list)[i], validate))
		default:
			out = append(out, input("And", "", &(*list)[i], validate))
		}
	}
	return out
}

func entered(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// another makes room for one more entry when the last one was used.
func another(list *[]string) bool {
	used := (*list)[len(*list)-1] != ""
	*list = append(entered(*list), "")
	return used
}

func number(empty bool, most int) func(string) error {
	return func(s string) error {
		s = strings.TrimSpace(s)
		if s == "" && empty {
			return nil
		}
		if n, err := strconv.Atoi(s); err != nil || n < 0 || n > most {
			return fmt.Errorf("enter a number from 0 to %d", most)
		}
		return nil
	}
}

func toInt(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func (f *jobForm) connect() job {
	db, u := f.dbSource(), f.u
	conn := f.v.Server.conn(f.v.Host, f.v.Port, db.User, f.v.Password)
	conn.Known = db.Databases
	if conn.Password == "" && !f.isNew {
		_, sec, _, _ := u.m.Settings()
		conn.Password = sec.Databases[f.v.Name+"/"+f.v.Source]
	}
	return func(ctx context.Context) (func(), error) {
		names, err := u.m.Databases(ctx, conn)
		for _, file := range conn.Known {
			if err == nil && conn.Type == "sqlite" && !slices.Contains(names, file) {
				err = errors.New(file + " does not exist, or cannot be read")
			}
		}
		return func() { f.v.Found = names }, err
	}
}

func (f *jobForm) dbSource() config.Source {
	s := f.v.DB
	at := f.v.Server.conn(f.v.Host, f.v.Port, s.User, "")
	s.Name, s.Type, s.Container, s.Host, s.Port, s.Socket, s.User = f.v.Source, at.Type, at.Container, at.Host, at.Port, at.Socket, at.User
	s.All = f.v.Which == "all" || s.Type == "redis"
	if s.Name == "" {
		s.Name = "db"
	}
	s.Databases = slices.Clone(s.Databases)
	if s.Type == "sqlite" {
		s.Databases, s.All = entered(f.v.DBFiles), false
	}
	if s.All {
		s.Databases = nil
	}
	return s
}

func (f *jobForm) sources() []config.Source {
	var out []config.Source
	if f.database() {
		out = append(out, f.dbSource())
	}
	if f.files() {
		name := f.v.Source
		if name == "" {
			name = "files"
		}
		out = append(out, config.Source{Name: name, Type: "files", Paths: entered(f.v.Paths), Exclude: entered(f.v.Excludes), FollowSymlinks: f.v.Follow})
	}
	return out
}

func (f *jobForm) destination() []page {
	v := f.v
	return []page{{title: "Destination", fields: one(func() huh.Field {
		c, _, _, _ := f.u.m.Settings()
		var options []huh.Option[string]
		for _, name := range manage.Sorted(c.Destinations) {
			options = append(options, huh.NewOption(name, name))
		}
		return pick("Where to?", "", &v.Destination, append(options, huh.NewOption("Add a destination…", addOne))...)
	}), open: func(tea.Msg) tea.Cmd {
		if v.Destination != addOne {
			return nil
		}
		return push(newDestination(f.u, "", func(name string) tea.Cmd { v.Destination = name; return pop() }))
	}}, {title: "Destination", skip: func() bool { return len(f.others()) == 0 }, info: func() string {
		return "Copies protect you when " + clean(v.Destination) + " is lost. A copy that fails is made up for by the next backup."
	}, fields: one(func() huh.Field {
		var options []huh.Option[string]
		for _, name := range f.others() {
			options = append(options, huh.NewOption(name, name))
		}
		return chooseMany("Copies in other places? Choose with the space key, or none", &v.Copies, options).Validate(func([]string) error { return nil })
	})}}
}

// others are the destinations that may hold a copy.
func (f *jobForm) others() []string {
	c, _, _, _ := f.u.m.Settings()
	return slices.DeleteFunc(manage.Sorted(c.Destinations), func(name string) bool { return name == f.v.Destination })
}

func (f *jobForm) destinations() []string {
	copies := slices.DeleteFunc(slices.Clone(f.v.Copies), func(name string) bool { return name == f.v.Destination })
	return append([]string{f.v.Destination}, copies...)
}

func (f *jobForm) schedule() []page {
	v := f.v
	return []page{
		{title: "Schedule", fields: one(func() huh.Field {
			return pick("How often?", "", &v.Kind, huh.NewOption("Every day", "daily"), huh.NewOption("Every week", "weekly"), huh.NewOption("Every month", "monthly"),
				huh.NewOption("Every few hours", "hours"), huh.NewOption("A cron expression", "custom"), huh.NewOption("Only by hand", "none"))
		})},
		{title: "Schedule", skip: func() bool { return v.Kind == "none" }, fields: func() []huh.Field {
			at := input("Time", "as 02:00; it is now "+f.u.now().Format("15:04")+" on this server", &v.Time, func(s string) error {
				if _, err := time.Parse("15:04", strings.TrimSpace(s)); err != nil {
					return errors.New("enter a time such as 02:00 or 18:30")
				}
				return nil
			})
			switch v.Kind {
			case "weekly":
				var days []huh.Option[string]
				for d := range 7 {
					days = append(days, huh.NewOption(time.Weekday(d).String(), strconv.Itoa(d)))
				}
				return []huh.Field{pick("Day", "", &v.WeekDay, days...), at}
			case "monthly":
				return []huh.Field{input("Day of the month", "1 to 28, so that every month has it", &v.MonthDay, func(s string) error {
					if n := toInt(s); n < 1 || n > 28 {
						return errors.New("enter a day from 1 to 28")
					}
					return nil
				}), at}
			case "hours":
				var every []huh.Option[string]
				for _, n := range evenHours {
					every = append(every, huh.NewOption(plural(n, "hour"), strconv.Itoa(n)))
				}
				return []huh.Field{pick("Every", "", &v.Every, every...)}
			case "custom":
				return []huh.Field{input("Cron expression", "minute, hour, day, month, weekday, such as 0 2 * * 1-5", &v.Custom, func(s string) error {
					_, err := config.ParseSchedule(strings.TrimSpace(s))
					return err
				})}
			}
			return []huh.Field{at}
		}},
	}
}

func (f *jobForm) cron() string {
	v := f.v
	p := plan{Kind: v.Kind, Every: toInt(v.Every), Custom: strings.TrimSpace(v.Custom)}
	if at, err := time.Parse("15:04", strings.TrimSpace(v.Time)); err == nil {
		p.Hour, p.Minute = at.Hour(), at.Minute()
	}
	switch v.Kind {
	case "none":
		return ""
	case "weekly":
		p.Day = toInt(v.WeekDay)
	case "monthly":
		p.Day = toInt(v.MonthDay)
	}
	if text := p.Cron(); readPlan(text) != readPlan(v.Job.Schedule) {
		return text
	}
	return v.Job.Schedule
}

func ownPassword(own, again *string) []huh.Field {
	return []huh.Field{secret("Password", "at least 12 characters", own, func(s string) error {
		if len([]rune(s)) < 12 {
			return errors.New("use at least 12 characters")
		}
		return nil
	}), secret("The same password again", "", again, func(s string) error {
		if s != *own {
			return errors.New("the two passwords are not the same")
		}
		return nil
	})}
}

func (f *jobForm) encryption() []page {
	v := f.v
	return []page{
		{title: "Encryption", info: func() string { return warn(noReturn) }, fields: one(func() huh.Field {
			return pick("How are the backups locked?", "", &v.Encrypt,
				huh.NewOption("A new password; this server keeps a copy to restore with", "password"),
				huh.NewOption("My own password; this server keeps a copy too", "own"),
				huh.NewOption("A new key pair; only you have the private key", "key"),
				huh.NewOption("A public key I already have", "public"))
		})},
		{title: "Encryption", skip: func() bool { return v.Encrypt != "own" }, fields: func() []huh.Field {
			return ownPassword(&v.Own, &v.Again)
		}},
		{title: "Encryption", skip: func() bool { return v.Encrypt != "public" }, fields: one(func() huh.Field {
			return input("Public key", "it starts with age1", &v.Public, func(s string) error {
				if strings.Contains(s, "AGE-SECRET-KEY-") {
					return errors.New("that is the private key; keep it away from this server and enter the public one")
				}
				return crypt.ValidRecipient(strings.TrimSpace(s))
			})
		})},
	}
}

// given is encryption the person brought along. It needs no proof.
func (f *jobForm) given(ch *manage.JobChange) bool {
	switch f.v.Encrypt {
	case "own":
		ch.Job.Encryption, ch.BackupPassword = config.Encryption{Mode: "password", Saved: true}, f.v.Own
	case "public":
		ch.Job.Encryption = config.Encryption{Mode: "key", Recipient: strings.TrimSpace(f.v.Public), Saved: true}
	default:
		return false
	}
	return true
}

func (f *jobForm) retention() []page {
	v := f.v
	return []page{
		{title: "Keep", info: func() string { return "How many backups to keep. Older ones are deleted after each good backup." }, fields: func() []huh.Field {
			var out []huh.Field
			for i, title := range []string{"Newest", "Days: the last one of each", "Weeks: the last one of each", "Months: the last one of each", "Years: the last one of each"} {
				out = append(out, input(title+" ", "", &v.Keep[i], number(false, 10000)).Inline(true))
			}
			return out
		}},
		{title: "Keep", check: func() job {
			r := f.keep()
			return only(func(context.Context) error { return r.Validate() })
		}, fields: func() []huh.Field {
			return []huh.Field{
				input("Keep every backup of the last days", "a number of days; may stay empty", &v.KeepAllDays, number(true, 10000)),
				input("Size limit in GB", "the oldest are deleted above it, whatever the rules say; empty is no limit", &v.MaxGB, func(s string) error {
					if _, err := sizeMB(s); err != nil {
						return errors.New("enter a number such as 50 or 1.5")
					}
					return nil
				}),
			}
		}},
	}
}

func sizeMB(s string) (int64, error) {
	if s = strings.TrimSpace(s); s == "" {
		return 0, nil
	}
	gb, err := strconv.ParseFloat(s, 64)
	if err == nil && (gb < 0 || gb > 1<<30 || math.IsNaN(gb)) {
		err = strconv.ErrRange
	}
	return int64(math.Ceil(gb * 1024)), err
}

func (f *jobForm) keep() config.Retention {
	k := f.v.Keep
	mb, _ := sizeMB(f.v.MaxGB)
	return config.Retention{Last: toInt(k[0]), Daily: toInt(k[1]), Weekly: toInt(k[2]), Monthly: toInt(k[3]), Yearly: toInt(k[4]),
		KeepAllDays: toInt(f.v.KeepAllDays), MaxSizeMB: mb}
}

func (f *jobForm) commands() []page {
	c := &f.v.Job.Commands
	return []page{{title: "Commands", info: func() string {
		return "Run by the shell of this server, as the user of Snapback. All may stay empty."
	}, fields: func() []huh.Field {
		return []huh.Field{
			input("Before each backup", "when it fails, there is no backup", &c.Before, nil),
			input("After a good backup", "", &c.Success, nil),
			input("After a failed or partial one", "", &c.Failure, nil),
			input("After every backup", "last of all, also when a command failed", &c.Always, nil),
		}
	}}, {title: "Commands", skip: func() bool { return !c.Any() }, fields: one(func() huh.Field {
		return input("Minutes", "how long each command may take", &f.v.Minutes, number(false, 1440))
	})}}
}

// restoreTest are the pages of Job.Test. The schedule of the form is the one of the test.
func (f *jobForm) restoreTest() []page {
	v := f.v
	kinds := func() (out []string) {
		for _, s := range v.Job.Sources {
			if !s.IsFiles() && s.Type != "redis" && s.Type != "sqlite" {
				out = append(out, s.Type)
			}
		}
		return out
	}
	none := func() bool { return len(kinds()) == 0 }
	same := func() bool { return none() || !v.Apart }
	pages := f.schedule()
	for i := range pages {
		pages[i].title = "Restore test"
	}
	pages[0].info = func() string {
		text := "The newest backup is loaded into databases of its own, checked, and removed again."
		if v.Job.Encryption.Mode == "key" {
			text += " This server has no private key, so it is done right after the next backup, from the same dumps."
		}
		return text
	}
	return slices.Concat(pages, []page{{title: "Restore test", skip: none, fields: one(func() huh.Field {
		return pickBool("On which server?", &v.Apart, "The one the databases come from", "Another one, only for tests")
	}), check: func() job {
		return func(context.Context) (func(), error) {
			return func() {
				if v.Apart && f.isNew {
					v.Server.set(kinds()[0], "")
				}
			}, nil
		}
	}},
		v.Server.page(f.u, same),
		v.Server.containerPage(same, func(c dbdump.Container) { v.DB.User, v.Password = c.User, c.Password }),
		clientPage(f.u, &v.Server.Client, same),
		{title: "Database", skip: same, busy: "Connecting…", check: f.connect, info: v.Server.info, fields: func() []huh.Field {
			about := "empty when the account has none"
			if !f.isNew {
				about = "leave empty to keep the saved one"
			}
			return v.Server.fields(&v.Host, &v.Port, &v.DB.User, &v.Password, about)
		}},
	})
}

func (f *jobForm) notify(skip func() bool) []page {
	return []page{{title: "Notifications", skip: skip, fields: one(func() huh.Field {
		return pickBool("When do you want a message?", &f.v.Job.NotifySuccess, "Only when a backup fails", "After every backup")
	})}}
}

// apply writes everything but the sources and the encryption into the job.
func (f *jobForm) apply() config.Job {
	j := f.v.Job
	j.Schedule, j.Retention = f.cron(), f.keep()
	j = j.WithDestinations(f.destinations())
	if j.Commands.Minutes = toInt(f.v.Minutes); j.Commands.Minutes == config.DefaultMinutes {
		j.Commands.Minutes = 0
	}
	return j
}

func (f *jobForm) newJob() (ch manage.JobChange, secret string, err error) {
	ch = manage.JobChange{Job: f.apply(), DBPasswords: map[string]string{}}
	ch.Job.Sources = f.sources()
	if f.database() {
		ch.DBPasswords[ch.Job.Sources[0].Name] = f.v.Password
	}
	if !f.given(&ch) {
		secret, err = generate(&ch, f.v.Encrypt)
		ch.Unproven = true
	}
	return ch, secret, err
}

func (f *jobForm) review() string {
	j := f.apply()
	lines := [][2]string{{"Name", f.v.Name}}
	for _, s := range f.sources() {
		lines = append(lines, [2]string{"Back up", sourceText(s)})
	}
	lines = append(lines, [2]string{"Where to", strings.Join(j.Destinations, ", ")}, [2]string{"When", scheduleText(j.Schedule)},
		[2]string{"Locked with", map[string]string{"password": "a new password", "own": "your own password", "key": "a new key pair", "public": "your public key"}[f.v.Encrypt]},
		[2]string{"Keep", retentionText(j.Retention)})
	var out []string
	for _, l := range lines {
		out = append(out, faint.Render(pad(l[0], 13))+cut(l[1], 200))
	}
	return strings.Join(out, "\n") + "\n\n" + warn(noReturn)
}

func sourceText(s config.Source) string {
	if s.IsFiles() {
		text := strings.Join(s.Paths, ", ")
		if len(s.Exclude) > 0 {
			text += " without " + strings.Join(s.Exclude, ", ")
		}
		return clean(text)
	}
	where := s.Host
	if s.Socket != "" {
		where = s.Socket
	}
	what := strings.Join(s.Databases, ", ")
	switch {
	case s.Type == "sqlite":
		return clean(what + " (sqlite)")
	case s.Type == "redis":
		what = "everything"
	case s.All:
		what = "all databases"
	}
	if s.Container != "" {
		where = "container " + s.Container
	}
	if s.User != "" {
		where = s.User + "@" + where
	}
	return clean(what + " (" + s.Type + ", " + where + ")")
}

func testText(j config.Job) string {
	text := scheduleText(j.Test.Schedule)
	if s := j.Test.Server; s != nil {
		text += ", on " + clean(cmp.Or(s.Container, s.Socket, s.Host))
	}
	return text
}

// newJobParts lists the parts of a job, so that one can be changed alone.
func newJobParts(u *env, name string) screen {
	return &list{u: u, title: name + " › Edit", empty: "Job " + name + " does not exist any more.", rows: func(c config.Config) []row {
		j, ok := c.Jobs[name]
		if !ok {
			return nil
		}
		var out []row
		for _, s := range j.Sources {
			out = append(out, row{id: "source " + s.Name, cells: []string{s.Name, sourceText(s)}})
		}
		lock, tell := "password", "after failures"
		if j.Encryption.Mode == "key" {
			lock = "key pair, " + j.Encryption.Recipient
		}
		if j.NotifySuccess {
			tell = "after every backup"
		}
		out = append(out, row{id: "destination", cells: []string{"Destination", strings.Join(j.Destinations, ", ")}},
			row{id: "schedule", cells: []string{"Schedule", scheduleText(j.Schedule)}},
			row{id: "encryption", cells: []string{"Encryption", clean(lock)}},
			row{id: "retention", cells: []string{"Retention", retentionText(j.Retention)}})
		for _, name := range j.Destinations[1:] {
			out = append(out, row{id: "retention " + name, cells: []string{"Retention of " + name, retentionText(j.Rules(name))}})
		}
		var when []string
		for _, l := range j.Commands.List() {
			when = append(when, l[0])
		}
		return append(out, row{id: "test", cells: []string{"Restore test", testText(j)}}, row{id: "commands", cells: []string{"Commands", cmp.Or(strings.Join(when, ", "), "none")}},
			row{id: "notify", cells: []string{"Notifications", tell}})
	}, actions: []action{
		{"enter", "Change", true, func(id string) tea.Cmd { return push(newJobPart(u, name, id)) }},
		{"n", "Add databases or files", false, func(string) tea.Cmd { return push(newJobPart(u, name, "")) }},
		{"x", "Remove databases or files", true, func(id string) tea.Cmd {
			source, ok := strings.CutPrefix(id, "source ")
			if !ok {
				return tell("Only what is backed up can be removed.")
			}
			return ask("Remove "+source+" from job "+name+"? New backups will not have it.", "Remove", act(u, "Saving…", func(ctx context.Context) (string, error) {
				c, _, _, err := u.m.Settings()
				if err != nil {
					return "", err
				}
				old := c.Jobs[name]
				j := old
				j.Sources = slices.DeleteFunc(slices.Clone(j.Sources), func(s config.Source) bool { return s.Name == source })
				return source + " was removed from job " + name, u.m.SaveJob(ctx, name, manage.JobChange{Job: j, Base: &old}, false)
			}, nil))
		}},
	}}
}

// newJobPart changes one part of a job; without a part it adds a source.
func newJobPart(u *env, name, part string) screen {
	c, _, _, _ := u.m.Settings()
	old, exists := c.Jobs[name]
	copied, isCopy := strings.CutPrefix(part, "retention ")
	start := old
	if isCopy {
		start.Retention = old.Rules(copied)
	}
	if part == "test" {
		start.Schedule = old.Test.Schedule
	}
	f, n := readJob(u, name, start), &notice{}
	source, isSource := strings.CutPrefix(part, "source ")
	at := slices.IndexFunc(old.Sources, func(s config.Source) bool { return s.Name == source })
	if !exists || isSource && at < 0 {
		return newRun(u, name, "", func(context.Context) (outcome, error) { return outcome{}, manage.ChangedElsewhere(name) })
	}
	var pages []page
	change := func(ch *manage.JobChange) { ch.Job = f.apply() }
	switch {
	case part == "" || isSource:
		if f.isNew = part == ""; !f.isNew {
			f.readSource(old.Sources[at])
		}
		pages = f.source()
		change = func(ch *manage.JobChange) {
			ch.Job.Sources = slices.Clone(old.Sources)
			if f.isNew {
				ch.Job.Sources = append(ch.Job.Sources, f.sources()...)
			} else {
				ch.Job.Sources[at] = f.sources()[0]
			}
			if f.database() && (f.isNew || f.v.Password != "") {
				ch.DBPasswords = map[string]string{f.v.Source: f.v.Password}
			}
		}
	case part == "destination":
		pages = f.destination()
	case part == "schedule":
		pages = f.schedule()
	case part == "encryption":
		pages = f.encryption()
		change = func(ch *manage.JobChange) { f.given(ch) }
	case part == "commands":
		pages = f.commands()
	case part == "test":
		f.isNew = old.Test.Server == nil
		if !f.isNew {
			f.readSource(*old.Test.Server)
			f.v.Apart = true
		}
		f.v.Source, f.v.Server.tests = config.TestServer, true
		pages = f.restoreTest()
		change = func(ch *manage.JobChange) {
			ch.Job.Test = config.RestoreTest{Schedule: f.cron()}
			if !f.v.Apart {
				return
			}
			s := f.dbSource()
			s.Name, s.All, s.Databases = "test", false, nil
			ch.Job.Test.Server = &s
			if f.isNew || f.v.Password != "" {
				ch.DBPasswords = map[string]string{config.TestServer: f.v.Password}
			}
		}
	case isCopy:
		pages = f.retention()
		change = func(ch *manage.JobChange) { ch.Job = old.WithRules(copied, f.keep()) }
	case part == "retention":
		pages = f.retention()
	default:
		pages = f.notify(nil)
	}
	made := func() bool { return part == "encryption" && (f.v.Encrypt == "password" || f.v.Encrypt == "key") }
	form := newForm(u, name, f.v, pages, func() tea.Cmd {
		if made() {
			return replace(renew(u, name, f.v.Encrypt, false))
		}
		return n.back(u)
	})
	form.save = func() job {
		if made() {
			return nil
		}
		ch := manage.JobChange{Job: old, Base: &old}
		change(&ch)
		return saving(n, func(ctx context.Context) error { return u.m.SaveJob(ctx, name, ch, false) })
	}
	return form
}
