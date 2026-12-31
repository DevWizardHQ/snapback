package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/state"
)

var databaseTypes = strings.Join(config.DatabaseTypes, ", ")

type jobFlags struct {
	free                     bool // the source may have no password, so none is asked
	cmd                      *cobra.Command
	db, files                config.Source
	source, removeSource     string
	dbSource                 string
	noPassword, newPassword  bool
	containerAccount         bool
	found                    dbdump.Container
	destinations             []string
	schedule, mode           string
	retentionFor             string
	sameRetention            bool
	publicKey                string
	retention                config.Retention
	notifySuccess            bool
	commands                 config.Commands
	testSchedule             string
	testServer               config.Source
	noTestServer             bool
	testPassword             *secretFlags
	password, backupPassword *secretFlags
}

func (f *jobFlags) add(c *cobra.Command) {
	f.cmd = c
	fl := c.Flags()
	fl.StringVar(&f.source, "source", "", "name of the source these flags describe")
	fl.StringVar(&f.db.Type, "type", "", "database type: "+databaseTypes)
	fl.StringVar(&f.db.Container, "container", "", "Docker container the database runs in")
	fl.BoolVar(&f.containerAccount, "container-account", false, "use the user and password from the container's own settings")
	fl.StringVar(&f.db.Host, "host", "localhost", "database host")
	fl.IntVar(&f.db.Port, "port", 0, "database port")
	fl.StringVar(&f.db.Socket, "socket", "", "database socket")
	fl.StringVar(&f.db.User, "user", "", "database user")
	f.password = (&secretFlags{name: "password", what: "database password"}).add(c)
	fl.BoolVar(&f.noPassword, "no-password", false, "the database account has no password")
	fl.StringArrayVar(&f.db.Databases, "database", nil, "database to back up; for sqlite the full path of its file (repeatable)")
	fl.BoolVar(&f.db.All, "all-databases", false, "back up every database, also ones made later")
	fl.StringArrayVar(&f.files.Paths, "path", nil, "file or folder to back up (repeatable)")
	fl.StringArrayVar(&f.files.Exclude, "exclude", nil, "path or pattern to leave out (repeatable)")
	fl.BoolVar(&f.files.FollowSymlinks, "follow-symlinks", false, "back up what links point to")
	fl.StringArrayVar(&f.destinations, "destination", nil, "where the backups go; repeat it for copies in other places, the main one first")
	fl.StringVar(&f.schedule, "schedule", "", "cron expression, such as \"0 2 * * *\"; empty means by hand only")
	fl.StringVar(&f.mode, "encryption", "password", "\"password\" or \"key\"")
	fl.StringVar(&f.publicKey, "public-key", "", "use this age public key; you already have its private key")
	f.backupPassword = (&secretFlags{name: "backup-password", what: "backup password"}).add(c)
	d := config.DefaultRetention()
	fl.IntVar(&f.retention.Last, "last", d.Last, "keep this many of the newest backups")
	fl.IntVar(&f.retention.Daily, "daily", d.Daily, "keep one for each of this many days")
	fl.IntVar(&f.retention.Weekly, "weekly", d.Weekly, "keep one for each of this many weeks")
	fl.IntVar(&f.retention.Monthly, "monthly", d.Monthly, "keep one for each of this many months")
	fl.IntVar(&f.retention.Yearly, "yearly", d.Yearly, "keep one for each of this many years")
	fl.IntVar(&f.retention.KeepAllDays, "keep-all-days", 0, "keep every backup of this many days")
	fl.Int64Var(&f.retention.MaxSizeMB, "max-size-mb", 0, "delete the oldest above this size; 0 is no limit")
	fl.StringVar(&f.retentionFor, "retention-for", "", "the counts given are for the copies in this destination only")
	fl.BoolVar(&f.sameRetention, "same-retention", false, "with --retention-for: use the counts of the main destination again")
	fl.StringVar(&f.commands.Before, "run-before", "", "shell command to run before each backup; when it fails there is no backup")
	fl.StringVar(&f.commands.Success, "run-after-success", "", "shell command to run after a complete backup")
	fl.StringVar(&f.commands.Failure, "run-after-failure", "", "shell command to run after a failed or partial backup")
	fl.StringVar(&f.commands.Always, "run-always", "", "shell command to run after every backup, last of all")
	fl.IntVar(&f.commands.Minutes, "run-minutes", 0, fmt.Sprintf("time limit of each command; 0 means %d minutes", config.DefaultMinutes))
	fl.StringVar(&f.testSchedule, "test-schedule", "", "cron expression for loading the newest backup as a try; empty means by hand only")
	fl.StringVar(&f.testServer.Type, "test-type", "", "type of a separate test server: mysql, mariadb, postgresql or mongodb")
	fl.StringVar(&f.testServer.Host, "test-host", "localhost", "host of the test server")
	fl.IntVar(&f.testServer.Port, "test-port", 0, "port of the test server")
	fl.StringVar(&f.testServer.Socket, "test-socket", "", "socket of the test server")
	fl.StringVar(&f.testServer.User, "test-user", "", "user on the test server")
	fl.StringVar(&f.testServer.Container, "test-container", "", "Docker container the test server runs in")
	f.testPassword = (&secretFlags{name: "test-password", what: "password for the test server"}).add(c)
	fl.BoolVar(&f.noTestServer, "no-test-server", false, "test on the servers the databases come from")
	fl.BoolVar(&f.notifySuccess, "notify-success", false, "notify after good backups too")
}

// findContainer reads what the container says about itself.
func (f *jobFlags) findContainer(ctx context.Context, a *app, old config.Job) error {
	name := f.db.Container
	for _, s := range old.Sources {
		if name == "" && !f.changed("container") && s.Container != "" && (f.source == "" || f.source == s.Name) {
			name = s.Container
		}
	}
	if name == "" {
		if f.containerAccount {
			return usage("--container-account needs --container")
		}
		return nil
	}
	all, err := a.m.Containers(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(c dbdump.Container) bool { return c.Name == name })
	switch {
	case i >= 0:
		f.found = all[i]
	case f.containerAccount || f.db.Type == "":
		return fmt.Errorf("no running database container is named %q", name)
	}
	if f.containerAccount && f.found.User+f.found.Password == "" {
		return fmt.Errorf("the settings of container %s name no account; give --user and --password-file", name)
	}
	if f.db.Type == "" && len(old.Sources) == 0 {
		f.db.Type = f.found.Type
	}
	return nil
}

func (f *jobFlags) changed(names ...string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return f.cmd.Flags().Changed(n) })
}

// set copies a flag's value only when the person gave it.
func set[T any](f *jobFlags, name string, to *T, value T) {
	if f.changed(name) {
		*to = value
	}
}

func (a *app) jobCmd() *cobra.Command {
	c := &cobra.Command{Use: "job", Short: "Manage backup jobs", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return c.Help() }}
	c.AddCommand(&cobra.Command{Use: "list", Short: "List jobs", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return a.jobList() }})

	var add, edit jobFlags
	addCmd := &cobra.Command{Use: "add <name>", Short: "Make a job", Args: cobra.ExactArgs(1),
		Example: `  snapback job add shop --type mysql --user backup --database shop --schedule "0 2 * * *"
  snapback job add www --path /var/www/html --exclude node_modules --encryption key`,
		RunE: func(c *cobra.Command, args []string) error { return a.jobSave(c.Context(), args[0], &add, true) }}
	add.add(addCmd)
	editCmd := &cobra.Command{Use: "edit <name>", Short: "Change a job; only the flags you give are changed", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error { return a.jobSave(c.Context(), args[0], &edit, false) }}
	edit.add(editCmd)
	editCmd.Flags().StringVar(&edit.removeSource, "remove-source", "", "remove this source from the job")
	editCmd.Flags().BoolVar(&edit.newPassword, "new-password", false, "make a new backup password; older backups keep theirs")

	var yes bool
	remove := &cobra.Command{Use: "remove <name>", Short: "Remove a job; its backups stay in storage", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error { return a.jobRemove(c.Context(), args[0], yes) }}
	remove.Flags().BoolVar(&yes, "yes", false, "do not ask")

	password := &secretFlags{name: "password", what: "backup password"}
	key := &secretFlags{name: "key", what: "private key"}
	enable := &cobra.Command{Use: "enable <name>", Short: "Let a job run", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error { return a.jobEnable(c.Context(), args[0], password, key) }}
	password.add(enable)
	key.add(enable)
	disable := &cobra.Command{Use: "disable <name>", Short: "Stop a job from running", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			err := a.m.DisableJob(c.Context(), args[0])
			if manage.Saved(err) {
				a.say("Job %s is disabled", args[0])
			}
			return err
		}}
	c.AddCommand(addCmd, editCmd, remove, enable, disable)
	return c
}

func missingJob(name string) error {
	return fmt.Errorf("job %q does not exist; see: snapback job list", name)
}

func (a *app) jobList() error {
	c, _, err := a.settings()
	if err != nil {
		return err
	}
	if len(c.Jobs) == 0 {
		fmt.Fprintln(a.out, "No jobs yet. Make one with: snapback job add")
		return nil
	}
	w := tabwriter.NewWriter(a.out, 2, 0, 2, ' ', 0)
	fmt.Fprintln(w, "JOB\tSTATE\tSCHEDULE\tLAST RUN\tDESTINATION\tENCRYPTION")
	for _, name := range manage.Sorted(c.Jobs) {
		j := c.Jobs[name]
		status, plan, last := "enabled", j.Schedule, "never"
		if !j.Enabled {
			status = "disabled"
		}
		if plan == "" {
			plan = "by hand"
		}
		if runs, err := state.Last(a.eng.Paths, name, 1); err == nil && len(runs) > 0 {
			last = runs[0].Result + " " + timeText(runs[0].Started)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", name, status, plan, last, strings.Join(j.Destinations, ", "), j.Encryption.Mode)
	}
	return w.Flush()
}

// change is what a job command wants to save, and how the person proves that a new secret is safe.
type change struct {
	manage.JobChange
	prove func(ctx context.Context) (string, error)
}

func (a *app) jobSave(ctx context.Context, name string, f *jobFlags, isNew bool) error {
	if !config.ValidName(name) {
		return usage("job name %q: use small letters, numbers and dashes", name)
	}
	c, sec, err := a.settings()
	if err != nil && !errors.Is(err, config.ErrNoConfig) {
		return err
	}
	old, exists := c.Jobs[name]
	switch {
	case isNew && exists:
		return fmt.Errorf("job %s exists; change it with: snapback job edit %s", name, name)
	case !isNew && !exists:
		return missingJob(name)
	case isNew:
		old = config.Job{Enabled: true, Retention: config.DefaultRetention()}
	}
	ch := change{JobChange: manage.JobChange{Job: old, DBPasswords: map[string]string{}}}
	ch.Job.Sources = slices.Clone(old.Sources)
	if !isNew {
		ch.Base = &old
	}
	if f.changed("container", "container-account") {
		if err := f.findContainer(ctx, a, old); err != nil {
			return err
		}
	}
	if err := f.applySources(&ch.Job); err != nil {
		return err
	}
	if err := f.applyRest(a, c, &ch.Job); err != nil {
		return err
	}
	if err := a.sourcePassword(ctx, name, f, &ch, sec); err != nil {
		return err
	}
	if err := a.testServer(ctx, name, f, &ch, sec); err != nil {
		return err
	}
	if err := a.encryption(ctx, f, &ch, isNew); err != nil {
		return err
	}
	check := c
	check.Jobs = map[string]config.Job{name: ch.Job}
	if err := check.Validate(); err != nil {
		return err
	}
	return a.saveJob(ctx, name, ch, isNew)
}

func (a *app) saveJob(ctx context.Context, name string, ch change, isNew bool) error {
	if ch.prove != nil && !isNew {
		if _, err := ch.prove(ctx); err != nil {
			return errors.Join(err, errors.New("the backup password or key was not changed"))
		}
		ch.Job.Encryption.Saved = true
	}
	ch.Unproven = ch.prove != nil && isNew
	err := a.m.SaveJob(ctx, name, ch.JobChange, isNew)
	if err == nil && ch.Unproven {
		proof, perr := ch.prove(ctx)
		if perr != nil {
			a.warn("job %s is saved but disabled, because the password or key was not typed back; finish with: snapback job enable %s", name, name)
			if errors.Is(perr, manage.ErrNotProven) {
				return errReported
			}
			return perr
		}
		err = a.m.EnableJob(ctx, name, proof)
	}
	if manage.Saved(err) {
		a.say("Job %s is saved", name)
	}
	if err == nil && isNew && !a.runChecks(ctx, name, false) {
		a.warn("the job is saved, but some checks failed")
	}
	return err
}

var (
	dbFlags   = []string{"type", "container", "container-account", "host", "port", "socket", "user", "database", "all-databases", "password-file", "password-stdin", "no-password"}
	fileFlags = []string{"path", "exclude", "follow-symlinks"}
)

func (f *jobFlags) applySources(j *config.Job) error {
	if f.removeSource != "" {
		n := len(j.Sources)
		j.Sources = slices.DeleteFunc(j.Sources, func(s config.Source) bool { return s.Name == f.removeSource })
		if len(j.Sources) == n {
			return fmt.Errorf("source %q does not exist", f.removeSource)
		}
	}
	db, files := f.changed(dbFlags...), f.changed(fileFlags...)
	if f.source != "" && db == files {
		return usage("--source names one source; give either database flags or file flags with it")
	}
	if db {
		s, err := f.pick(j, "db", false)
		if err != nil {
			return err
		}
		kind := cmp.Or(f.db.Type, f.found.Type, s.Type)
		if kind == "" {
			return usage("a new database source needs --type %s", databaseTypes)
		}
		if dbdump.Family(kind) != dbdump.Family(s.Type) {
			if s.Type != "" && f.source == "" {
				return usage("source %s is %s, not %s; use --source NEW_NAME to add another one, or --source %s to change this one", s.Name, s.Type, kind, s.Name)
			}
			*s = config.Source{Name: s.Name}
			if kind != "sqlite" {
				s.Host = f.db.Host
			}
		}
		s.Type = kind
		if f.changed("container") {
			s.Container = f.db.Container
			s.Host, s.Port, s.Socket = "", 0, ""
		}
		set(f, "host", &s.Host, f.db.Host)
		set(f, "port", &s.Port, f.db.Port)
		set(f, "socket", &s.Socket, f.db.Socket)
		set(f, "user", &s.User, f.db.User)
		if f.changed("database") {
			s.Databases, s.All = f.db.Databases, false
		}
		if f.db.All {
			s.Databases, s.All = nil, true
		}
		if f.containerAccount {
			s.User = f.found.User
		}
		s.All = s.All || s.Type == "redis"
		f.free = s.Type == "sqlite" || s.Type == "mongodb" && s.User == ""
	}
	if files {
		s, err := f.pick(j, "files", true)
		if err != nil {
			return err
		}
		s.Type = "files"
		set(f, "path", &s.Paths, f.files.Paths)
		set(f, "exclude", &s.Exclude, f.files.Exclude)
		set(f, "follow-symlinks", &s.FollowSymlinks, f.files.FollowSymlinks)
	}
	if len(j.Sources) == 0 {
		return usage("say what to back up: --type and --database for a database, --path for files")
	}
	return nil
}

// pick finds the source the flags are about, or adds a new one.
func (f *jobFlags) pick(j *config.Job, fallback string, files bool) (*config.Source, error) {
	name := f.source
	if name == "" {
		var same []string
		for _, s := range j.Sources {
			if s.IsFiles() == files {
				same = append(same, s.Name)
			}
		}
		if len(same) > 1 {
			return nil, usage("choose one with --source: %s", strings.Join(same, ", "))
		}
		name = append(same, fallback)[0]
	}
	i := slices.IndexFunc(j.Sources, func(s config.Source) bool { return s.Name == name })
	if i < 0 {
		j.Sources = append(j.Sources, config.Source{Name: name})
		i = len(j.Sources) - 1
	} else if j.Sources[i].IsFiles() != files {
		return nil, usage("source %s is of another kind", name)
	}
	if !files {
		f.dbSource = name
	}
	return &j.Sources[i], nil
}

func (f *jobFlags) applyRest(a *app, c config.Config, j *config.Job) error {
	if len(j.Destinations) == 0 || f.changed("destination") {
		var names []string
		for _, given := range append(f.destinations, "")[:max(1, len(f.destinations))] {
			name, err := a.onlyDestination(given)
			if errors.Is(err, config.ErrNoConfig) {
				err = errors.New("there is no destination yet; make one with: snapback destination add")
			}
			if err != nil {
				return err
			}
			names = append(names, name)
		}
		*j = j.WithDestinations(names)
	}
	if f.changed("schedule") && f.schedule != "" {
		if _, err := config.ParseSchedule(f.schedule); err != nil {
			return usage("%v", err)
		}
	}
	set(f, "schedule", &j.Schedule, f.schedule)
	set(f, "test-schedule", &j.Test.Schedule, f.testSchedule)
	run, given := &j.Commands, f.commands
	set(f, "run-before", &run.Before, given.Before)
	set(f, "run-after-success", &run.Success, given.Success)
	set(f, "run-after-failure", &run.Failure, given.Failure)
	set(f, "run-always", &run.Always, given.Always)
	set(f, "run-minutes", &run.Minutes, given.Minutes)
	set(f, "notify-success", &j.NotifySuccess, f.notifySuccess)
	return f.applyRetention(j)
}

var retentionFlags = []string{"last", "daily", "weekly", "monthly", "yearly", "keep-all-days", "max-size-mb"}

func (f *jobFlags) applyRetention(j *config.Job) error {
	counts := f.changed(retentionFlags...)
	switch {
	case f.retentionFor == "" && f.sameRetention:
		return usage("--same-retention needs --retention-for")
	case f.retentionFor != "" && !slices.Contains(j.Destinations, f.retentionFor):
		return usage("the job has no destination %s", f.retentionFor)
	case f.retentionFor != "" && counts == f.sameRetention:
		return usage("with --retention-for give either counts, such as --daily, or --same-retention")
	case f.sameRetention:
		*j = j.WithRules(f.retentionFor, j.Retention)
		return nil
	}
	rules, from := j.Rules(f.retentionFor), f.retention
	r := &rules
	set(f, "last", &r.Last, from.Last)
	set(f, "daily", &r.Daily, from.Daily)
	set(f, "weekly", &r.Weekly, from.Weekly)
	set(f, "monthly", &r.Monthly, from.Monthly)
	set(f, "yearly", &r.Yearly, from.Yearly)
	set(f, "keep-all-days", &r.KeepAllDays, from.KeepAllDays)
	set(f, "max-size-mb", &r.MaxSizeMB, from.MaxSizeMB)
	*j = j.WithRules(f.retentionFor, rules)
	return nil
}

func (a *app) sourcePassword(ctx context.Context, job string, f *jobFlags, ch *change, sec config.Secrets) error {
	if !f.changed(dbFlags...) {
		return nil
	}
	key := job + "/" + f.dbSource
	_, saved := sec.Databases[key]
	if f.containerAccount {
		ch.DBPasswords[f.dbSource] = f.found.Password
		return nil
	}
	if f.noPassword || f.free && !saved && !f.password.given() {
		ch.DBPasswords[f.dbSource] = ""
		return nil
	}
	if saved && !f.password.given() {
		return nil
	}
	text, err := f.password.get(ctx, a)
	ch.DBPasswords[f.dbSource] = text
	return err
}

var testFlags = []string{"test-type", "test-host", "test-port", "test-socket", "test-user", "test-container", "test-password-file", "test-password-stdin"}

func (a *app) testServer(ctx context.Context, job string, f *jobFlags, ch *change, sec config.Secrets) error {
	given := f.changed(testFlags...)
	switch {
	case f.noTestServer && given:
		return usage("--no-test-server goes without the other --test flags of a server")
	case f.noTestServer:
		ch.Job.Test.Server = nil
	}
	if !given {
		return nil
	}
	s := config.Source{Name: "test", Host: f.testServer.Host}
	if ch.Job.Test.Server != nil {
		s = *ch.Job.Test.Server
	} else if f.testServer.Type == "" {
		return usage("a test server needs --test-type")
	}
	from := f.testServer
	set(f, "test-type", &s.Type, from.Type)
	set(f, "test-host", &s.Host, from.Host)
	set(f, "test-port", &s.Port, from.Port)
	set(f, "test-socket", &s.Socket, from.Socket)
	set(f, "test-user", &s.User, from.User)
	if f.changed("test-container") {
		s.Container, s.Host, s.Port, s.Socket = from.Container, "", 0, ""
	}
	ch.Job.Test.Server = &s
	_, saved := sec.Databases[job+"/"+config.TestServer]
	if !f.testPassword.given() && (saved || s.User == "") {
		return nil
	}
	text, err := f.testPassword.get(ctx, a)
	ch.DBPasswords[config.TestServer] = text
	return err
}

func (a *app) encryption(ctx context.Context, f *jobFlags, ch *change, isNew bool) error {
	e := &ch.Job.Encryption
	mode := f.mode
	if f.publicKey != "" {
		if f.changed("encryption") && mode != "key" {
			return usage("--public-key belongs to --encryption key")
		}
		mode = "key"
	} else if !f.changed("encryption") && !isNew {
		mode = e.Mode
	}
	switch mode {
	case "password", "key":
	default:
		return usage("--encryption %q: use \"password\" or \"key\"", mode)
	}
	if mode == "key" && (f.backupPassword.given() || f.newPassword) {
		return usage("a job with a key has no backup password")
	}
	wantsNew := isNew || mode != e.Mode || f.publicKey != "" || f.backupPassword.given() || f.newPassword ||
		f.changed("encryption") && !e.Saved
	if !wantsNew {
		return nil
	}
	*e = config.Encryption{Mode: mode, Recipient: f.publicKey}
	if f.publicKey != "" {
		e.Saved = true
		return crypt.ValidRecipient(f.publicKey)
	}
	if f.backupPassword.given() {
		text, err := f.backupPassword.read(a)
		if err == nil && text == "" {
			err = errors.New("the backup password is empty")
		}
		ch.BackupPassword, e.Saved = text, true
		return err
	}
	if !a.tty {
		return usage("a new password or key must be typed back in a terminal; without one use --backup-password-file or --public-key")
	}
	if mode == "key" {
		private, public, err := crypt.GenerateKey()
		if err != nil {
			return err
		}
		e.Recipient = public
		ch.prove = func(ctx context.Context) (string, error) {
			a.show("Private key of this job:", private, "Save it now, away from this server. It is not kept here and cannot be shown again.\n"+
				"Without it nobody can ever open these backups.")
			return a.prove(ctx, "Paste the private key back from where you saved it", func(got string) string { return manage.WrongKey(public, got) })
		}
		return nil
	}
	return a.newPassword(ch)
}

func (a *app) newPassword(ch *change) error {
	text, err := crypt.GeneratePassword()
	if err != nil {
		return err
	}
	ch.BackupPassword = text
	ch.prove = func(ctx context.Context) (string, error) {
		a.show("Backup password of this job:", text, "Save it now, away from this server. If the server is lost, you need it to open the backups.")
		return a.prove(ctx, "Type the password back from where you saved it", func(got string) string { return manage.WrongPassword(text, got) })
	}
	return nil
}

func (a *app) jobEnable(ctx context.Context, name string, password, key *secretFlags) error {
	c, _, err := a.settings()
	if err != nil {
		return err
	}
	text := ""
	if e := c.Jobs[name].Encryption; !e.Saved {
		wrong, err := a.m.Wrong(name)
		if err != nil {
			return err
		}
		proof, prompt := key, "Paste the private key back from where you saved it"
		if e.Mode == "password" {
			proof, prompt = password, "Type the password back from where you saved it"
		}
		switch {
		case proof.given():
			text, err = proof.read(a)
		case !a.tty:
			return usage("prove that the %s is saved with --%s-file", proof.what, proof.name)
		default:
			text, err = a.prove(ctx, prompt, wrong)
		}
		if errors.Is(err, manage.ErrNotProven) {
			err = fmt.Errorf("job %s stays disabled", name)
		}
		if err == nil && wrong(text) != "" {
			err = errors.New(wrong(text))
		}
		if err != nil {
			return err
		}
	}
	err = a.m.EnableJob(ctx, name, text)
	if manage.Saved(err) {
		a.say("Job %s is enabled", name)
	}
	return err
}

func (a *app) jobRemove(ctx context.Context, name string, yes bool) error {
	c, _, err := a.settings()
	if err != nil {
		return err
	}
	if _, ok := c.Jobs[name]; !ok {
		return missingJob(name)
	}
	if err := a.confirm(ctx, yes, fmt.Sprintf("Remove job %s? Its backups stay in storage.", name)); err != nil {
		return err
	}
	err = a.m.RemoveJob(ctx, name)
	if manage.Saved(err) {
		a.say("Job %s is removed. Its backups stay in storage, and its backup password stays in the secrets file", name)
	}
	return err
}

func (a *app) runChecks(ctx context.Context, job string, always bool) bool {
	good := true
	for _, c := range a.eng.TestJob(ctx, job) {
		if c.Err != nil {
			good = false
			fmt.Fprintf(a.errOut, "✗ %s: %s\n", c.Name, a.eng.Redactor.String(c.Err.Error()))
			a.m.Log.Write(fmt.Sprintf("check failed: %s: %v", c.Name, a.eng.Redactor.String(c.Err.Error())))
		} else if always {
			fmt.Fprintf(a.out, "✓ %s\n", c.Name)
		}
	}
	return good
}
