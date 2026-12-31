package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
)

type restoreFlags struct {
	cmd *cobra.Command
	locationFlags
	databases                                  []string
	overwrite, createRoles, noSafety, yes      bool
	adminUser, folder                          string
	conn                                       dbdump.Conn
	password, key, adminPassword, connPassword *secretFlags
	req                                        engine.RestoreRequest
}

func (a *app) restoreCmd() *cobra.Command {
	var f restoreFlags
	c := &cobra.Command{Use: "restore [job]", Short: "Restore databases and files from a backup", Args: cobra.MaximumNArgs(1),
		Example: `  snapback restore shop --db shop:shop_copy
  snapback restore shop --db shop --overwrite
  snapback restore shop --files /var/www/html --to /tmp/restored
  snapback restore --file backup.tar.zst.age --key-file key.txt --files / --to out`}
	f.cmd = c
	fl := c.Flags()
	f.locationFlags.add(c)
	fl.StringVar(&f.req.ID, "backup", engine.Latest, "backup ID, or \"latest\" for the newest complete one")
	fl.StringArrayVar(&f.databases, "db", nil, "database to restore, as NAME, NAME:NEW_NAME or SOURCE/NAME:NEW_NAME (repeatable)")
	fl.BoolVar(&f.overwrite, "overwrite", false, "replace databases that exist")
	fl.StringArrayVar(&f.req.Files, "files", nil, "file or folder to restore, by its original path; \"/\" is everything (repeatable)")
	fl.StringVar(&f.req.Dir, "to", "", "put the files under this folder")
	fl.BoolVar(&f.req.InPlace, "in-place", false, "put the files back in their original place")
	fl.StringVar(&f.req.LocalFile, "file", "", "restore from this local backup file")
	fl.StringVar(&f.adminUser, "admin-user", "", "database account to use for this restore only")
	f.adminPassword = (&secretFlags{name: "admin-password", what: "admin password"}).add(c)
	f.password = (&secretFlags{name: "password", what: "backup password"}).add(c)
	f.key = (&secretFlags{name: "key", what: "private key"}).add(c)
	fl.StringVar(&f.conn.Type, "db-type", "", "restore into another server: "+databaseTypes)
	fl.StringVar(&f.conn.Container, "db-container", "", "the Docker container it runs in")
	fl.StringVar(&f.folder, "db-to", "", "write the databases as files into this folder, without a server")
	fl.StringVar(&f.conn.Host, "db-host", "localhost", "its host")
	fl.IntVar(&f.conn.Port, "db-port", 0, "its port")
	fl.StringVar(&f.conn.Socket, "db-socket", "", "its socket")
	fl.StringVar(&f.conn.User, "db-user", "", "its user")
	f.connPassword = (&secretFlags{name: "db-password", what: "database password"}).add(c)
	fl.BoolVar(&f.createRoles, "create-roles", false, "create missing PostgreSQL roles, without login")
	fl.BoolVar(&f.noSafety, "no-safety", false, "do not keep a copy of a database before replacing it")
	fl.BoolVar(&f.yes, "yes", false, "do not ask")
	c.RunE = func(c *cobra.Command, args []string) error { return a.restore(c.Context(), &f, args) }
	return c
}

func (a *app) restore(ctx context.Context, f *restoreFlags, args []string) error {
	r := &f.req
	r.NoSafety, r.CreateRoles = f.noSafety, f.createRoles
	if len(f.databases)+len(r.Files) == 0 {
		return usage("choose what to restore with --db or --files; see what is there with: snapback list")
	}
	if len(r.Files) > 0 && (r.Dir != "") == r.InPlace {
		return usage("for files use either --to FOLDER or --in-place")
	}
	if f.conn.Type == "" {
		for _, n := range []string{"container", "host", "port", "socket", "user", "password-file", "password-stdin"} {
			if f.cmd.Flags().Changed("db-" + n) {
				return usage("--db-%s names another server, so it needs --db-type as well", n)
			}
		}
	}
	if f.folder != "" && len(f.databases) == 0 {
		return usage("--db-to is for databases; name them with --db")
	}
	job := ""
	if len(args) > 0 || r.LocalFile == "" {
		var err error
		if job, err = a.oneJob(args); err != nil {
			return err
		}
	}
	var err error
	if r.Location, err = f.location(a, job); err != nil {
		return err
	}
	for _, d := range f.databases {
		t := engine.DBTarget{Database: d, Overwrite: f.overwrite}
		if source, rest, ok := strings.Cut(d, "/"); ok && source != "" {
			t.Source, t.Database = source, rest
		}
		if name, as, ok := strings.Cut(t.Database, ":"); ok {
			t.Database, t.As = name, as
		}
		if t.As == "" {
			t.As = t.Database
		}
		t.Folder = f.folder
		r.Databases = append(r.Databases, t)
	}
	if err := a.restoreSecrets(ctx, f); err != nil {
		return err
	}
	if err := a.confirmRestore(ctx, f); err != nil {
		return err
	}
	res, err := a.tryRestore(ctx, f)
	for _, d := range res.Databases {
		if d.File != "" {
			a.say("Database %s is in %s", d.Target.Database, d.File)
		} else if d.Err == nil {
			a.say("Restored database %s as %s", d.Target.Database, d.Target.As)
			if d.SafetyFile != "" {
				a.say("  The data it replaced is kept for 7 days in %s", d.SafetyFile)
			}
		}
	}
	for _, w := range res.Warnings {
		a.warn("%s", w)
	}
	if len(res.Files) > 0 {
		a.say("Restored %s", strings.Join(res.Files, ", "))
	}
	if errors.Is(err, engine.ErrExists) {
		return fmt.Errorf("%w; restore under a new name with --db NAME:NEW_NAME, or replace it with --overwrite", err)
	}
	return err
}

func (a *app) restoreSecrets(ctx context.Context, f *restoreFlags) error {
	r := &f.req
	switch {
	case f.key.given():
		text, err := f.key.read(a)
		if err != nil {
			return err
		}
		if err := unlockWith(r, text, true); err != nil {
			return err
		}
	case f.password.given():
		text, err := f.password.read(a)
		if err != nil {
			return err
		}
		if err := unlockWith(r, text, false); err != nil {
			return err
		}
	}
	if f.conn.Type != "" {
		if !slices.Contains(config.DatabaseTypes, f.conn.Type) {
			return usage("--db-type %q: use one of %s", f.conn.Type, databaseTypes)
		}
		if f.conn.Container != "" && !f.cmd.Flags().Changed("db-host") {
			f.conn.Host = ""
		}
		if f.conn.User != "" || f.conn.Type == "redis" && f.connPassword.given() || !slices.Contains([]string{"mongodb", "redis", "sqlite"}, f.conn.Type) {
			var err error
			if f.conn.Password, err = f.connPassword.get(ctx, a); err != nil {
				return err
			}
		}
		for i := range r.Databases {
			r.Databases[i].Conn = &f.conn
		}
	}
	if f.adminUser != "" {
		return a.useAdmin(ctx, f)
	}
	return nil
}

func unlockWith(r *engine.RestoreRequest, text string, key bool) error {
	r.ZipPassword = text
	open := manage.Unlock
	if key {
		open = crypt.KeyOpener
	}
	o, err := open(text)
	r.Opener = &o
	return err
}

func (a *app) useAdmin(ctx context.Context, f *restoreFlags) error {
	password, err := f.adminPassword.get(ctx, a)
	if err != nil {
		return err
	}
	for i, t := range f.req.Databases {
		conn := f.conn
		if conn.Type == "" {
			if conn, err = a.eng.Connection(f.req.Location.Job, t.Source); err != nil {
				return err
			}
		}
		conn.User, conn.Password = f.adminUser, password
		f.req.Databases[i].Conn = &conn
	}
	return nil
}

func (a *app) confirmRestore(ctx context.Context, f *restoreFlags) error {
	if f.yes {
		return nil
	}
	if !a.tty {
		return usage("a restore asks before it starts. Add --yes to go on without a terminal")
	}
	from := f.req.ID
	if f.req.LocalFile != "" {
		from = f.req.LocalFile
	}
	fmt.Fprintf(a.errOut, "Restore from %s:\n", from)
	for _, t := range f.req.Databases {
		if t.Folder != "" {
			fmt.Fprintf(a.errOut, "  database %s as a file in %s\n", t.Database, t.Folder)
			continue
		}
		fmt.Fprintf(a.errOut, "  database %s as %s%s\n", t.Database, t.As, a.server(f.req.Location.Job, t))
	}
	for _, p := range f.req.Files {
		to := f.req.Dir
		if f.req.InPlace {
			to = "its original place, replacing files with the same name"
		}
		fmt.Fprintf(a.errOut, "  files %s to %s\n", p, to)
	}
	if !f.overwrite || len(f.req.Databases) == 0 || f.folder != "" {
		return a.confirm(ctx, false, "Go on?")
	}
	for _, t := range f.req.Databases {
		text, err := a.ask(ctx, fmt.Sprintf("%s will be replaced, and what uses it is disconnected; stop programs that have a SQLite file open. Type its name to go on", t.As), false)
		if err != nil {
			return err
		}
		if text != t.As {
			return errCancelled
		}
	}
	return nil
}

func (a *app) server(job string, t engine.DBTarget) string {
	c := t.Conn
	if c == nil {
		saved, err := a.eng.Connection(job, t.Source)
		if err != nil {
			return ""
		}
		c = &saved
	}
	at := cmp.Or(c.Host, c.Socket)
	switch {
	case c.Type == "sqlite":
		return ""
	case c.Container != "":
		at = "container " + c.Container
	case c.User != "":
		at = c.User + "@" + at
	}
	return fmt.Sprintf(" (%s, %s)", c.Type, at)
}

// tryRestore asks for what is missing and tries again, once for each reason.
func (a *app) tryRestore(ctx context.Context, f *restoreFlags) (engine.RestoreResult, error) {
	asked := map[string]bool{}
	for {
		res, err := a.eng.Restore(ctx, f.req)
		var admin *engine.NeedAdminError
		var roles *engine.MissingRolesError
		switch {
		case errors.Is(err, engine.ErrNeedKey), errors.Is(err, crypt.ErrWrongKey) && f.req.Opener == nil:
			if !a.tty {
				return res, usage("%v; use --password-file or --key-file", err)
			}
			if asked["key"] {
				return res, err
			}
			asked["key"] = true
			text, aerr := a.ask(ctx, "Backup password or private key", true)
			if aerr != nil {
				return res, aerr
			}
			a.eng.Redactor.Add(text)
			if uerr := unlockWith(&f.req, text, false); uerr != nil {
				return res, uerr
			}
		case errors.As(err, &admin):
			if !a.tty || asked["admin"] {
				return res, fmt.Errorf("%w; use --admin-user", err)
			}
			asked["admin"] = true
			fmt.Fprintln(a.errOut, err)
			user, aerr := a.ask(ctx, "Admin user (used for this restore only)", false)
			if aerr != nil {
				return res, aerr
			}
			f.adminUser = user
			if uerr := a.useAdmin(ctx, f); uerr != nil {
				return res, uerr
			}
		case errors.As(err, &roles):
			if !a.tty || f.req.CreateRoles {
				return res, fmt.Errorf("%w; create them, or use --create-roles", err)
			}
			fmt.Fprintln(a.errOut, err)
			if cerr := a.confirm(ctx, false, "Create them without login?"); cerr != nil {
				return res, cerr
			}
			f.req.CreateRoles = true
		default:
			return res, err
		}
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }
