package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/notify"
	"github.com/DevWizardHQ/snapback/internal/storage"
	"github.com/DevWizardHQ/snapback/internal/v1"
)

func group(use, short string, subs ...*cobra.Command) *cobra.Command {
	c := &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return c.Help() }}
	c.AddCommand(subs...)
	return c
}

func (a *app) destinationCmd() *cobra.Command {
	var d config.Destination
	var keyID string
	var yes bool
	secret := &secretFlags{name: "secret-key", what: "secret access key"}
	add := &cobra.Command{Use: "add <name>", Short: "Add or replace a destination, after testing it", Args: cobra.ExactArgs(1),
		Example: `  snapback destination add main --bucket backups --region eu-central-1 --access-key-id AKIA...
  snapback destination add main --remote my-rclone-remote --bucket backups --path servers`}
	fl := add.Flags()
	fl.StringVar(&d.Bucket, "bucket", "", "bucket name")
	fl.StringVar(&d.Path, "path", "", "folder inside the bucket")
	fl.StringVar(&d.Provider, "provider", "", "S3 provider as rclone names it, such as AWS, Cloudflare or Minio")
	fl.StringVar(&d.Region, "region", "", "S3 region")
	fl.StringVar(&d.Endpoint, "endpoint", "", "S3 endpoint, for storage other than AWS")
	fl.StringVar(&keyID, "access-key-id", "", "S3 access key ID")
	secret.add(add)
	fl.StringVar(&d.Remote, "remote", "", "use this existing rclone remote instead of S3 keys")
	fl.BoolVar(&yes, "yes", false, "replace an existing destination without asking")
	add.RunE = func(c *cobra.Command, args []string) error {
		return a.destinationAdd(c.Context(), args[0], d, keyID, secret, yes)
	}

	list := &cobra.Command{Use: "list", Short: "List destinations", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		c, _, err := a.settings()
		if err != nil {
			return err
		}
		for _, name := range sorted(c.Destinations) {
			d := c.Destinations[name]
			from := "S3 " + d.Endpoint
			if d.Type == "rclone" {
				from = "rclone " + d.Remote
			}
			fmt.Fprintf(a.out, "%s  %s  %s\n", name, strings.TrimSpace(from), strings.TrimSuffix(d.Bucket+"/"+d.Path, "/"))
		}
		return nil
	}}
	var removeYes bool
	remove := &cobra.Command{Use: "remove <name>", Short: "Forget a destination; its backups stay there", Args: cobra.ExactArgs(1)}
	remove.Flags().BoolVar(&removeYes, "yes", false, "do not ask")
	remove.RunE = func(c *cobra.Command, args []string) error {
		if err := a.confirm(c.Context(), removeYes, "Forget destination "+args[0]+"? Its backups stay there."); err != nil {
			return err
		}
		return a.eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
			if _, ok := c.Destinations[args[0]]; !ok {
				return fmt.Errorf("destination %q does not exist", args[0])
			}
			for _, job := range sorted(c.Jobs) {
				if slices.Contains(c.Jobs[job].Destinations, args[0]) {
					return fmt.Errorf("destination %s is used by job %s", args[0], job)
				}
			}
			delete(c.Destinations, args[0])
			delete(s.S3, args[0])
			return nil
		})
	}
	return group("destination", "Manage where backups go", list, add, remove)
}

func (a *app) destinationAdd(ctx context.Context, name string, d config.Destination, keyID string, secret *secretFlags, yes bool) error {
	if d.Bucket == "" {
		return usage("--bucket is missing")
	}
	var keys config.S3Keys
	d.Type = "rclone"
	if d.Remote == "" {
		if keyID == "" {
			return usage("give --access-key-id, or --remote for an existing rclone remote")
		}
		d.Type = "s3"
		text, err := secret.get(ctx, a)
		if err != nil {
			return err
		}
		keys = config.S3Keys{AccessKeyID: keyID, SecretAccessKey: text}
	}
	if err := (config.Config{Destinations: map[string]config.Destination{name: d}}).Validate(); err != nil {
		return usage("%v", err)
	}
	c, _, err := a.settings()
	if err != nil && !errors.Is(err, config.ErrNoConfig) {
		return err
	}
	if old, ok := c.Destinations[name]; ok {
		question := "Destination " + name + " exists. Replace it?"
		if old.Bucket != d.Bucket || old.Path != d.Path {
			question = "Destination " + name + " exists with another bucket or path; its backups will no longer be listed or pruned. Replace it?"
		}
		if err := a.confirm(ctx, yes, question); err != nil {
			return err
		}
	}
	var store storage.Store
	if store, err = a.eng.OpenStorage(d, keys); err == nil {
		err = store.Check(ctx)
	}
	if err != nil {
		return fmt.Errorf("the destination does not work and was not saved: %w", err)
	}
	err = a.eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		if c.Destinations == nil {
			c.Destinations = map[string]config.Destination{}
		}
		c.Destinations[name] = d
		delete(s.S3, name)
		if d.Type == "s3" {
			put(&s.S3, map[string]config.S3Keys{name: keys})
		}
		return nil
	})
	if err == nil {
		a.say("Destination %s works and is saved", name)
	}
	return err
}

func (a *app) notifyCmd() *cobra.Command {
	var kind string
	address := &secretFlags{name: "url", what: "webhook address"}
	add := &cobra.Command{Use: "add <name>", Short: "Add a channel, after sending a test message", Args: cobra.ExactArgs(1)}
	add.Flags().StringVar(&kind, "type", "", "slack, discord or webhook")
	address.add(add)
	add.RunE = func(c *cobra.Command, args []string) error {
		ch := config.Channel{Name: args[0], Type: kind}
		if err := (config.Config{Notify: []config.Channel{ch}}).Validate(); err != nil {
			return usage("%v", err)
		}
		text, err := address.get(c.Context(), a)
		if err != nil {
			return err
		}
		cfg, _, err := a.settings()
		if err != nil && !errors.Is(err, config.ErrNoConfig) {
			return err
		}
		test := notify.Event{Server: cfg.Server.Name, Job: "test", Result: "test", Message: "notifications work", Time: time.Now()}
		if err := notify.Send(c.Context(), []config.Channel{ch}, map[string]string{ch.Name: text}, test); err != nil {
			return fmt.Errorf("the test message failed, so nothing was saved: %w", err)
		}
		err = a.eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
			c.Notify = append(slices.DeleteFunc(c.Notify, func(o config.Channel) bool { return o.Name == ch.Name }), ch)
			put(&s.Webhooks, map[string]string{ch.Name: text})
			return nil
		})
		if err == nil {
			a.say("Notification %s is saved; a test message was sent", ch.Name)
		}
		return err
	}
	list := &cobra.Command{Use: "list", Short: "List channels", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		c, _, err := a.settings()
		for _, ch := range c.Notify {
			fmt.Fprintf(a.out, "%s  %s\n", ch.Name, ch.Type)
		}
		return err
	}}
	remove := &cobra.Command{Use: "remove <name>", Short: "Remove a channel", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		return a.eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
			n := len(c.Notify)
			c.Notify = slices.DeleteFunc(c.Notify, func(o config.Channel) bool { return o.Name == args[0] })
			if len(c.Notify) == n {
				return fmt.Errorf("notification %q does not exist", args[0])
			}
			delete(s.Webhooks, args[0])
			return nil
		})
	}}
	return group("notify", "Manage notifications", list, add, remove)
}

func (a *app) serverCmd() *cobra.Command {
	change := func(done string, f func(*config.Config) error) error {
		var server config.Server
		err := a.eng.Store.Update(func(c *config.Config, _ *config.Secrets) error {
			err := f(c)
			server = c.Server
			return err
		})
		if err == nil {
			a.say(done, storage.ServerDir(server))
		}
		return err
	}
	show := &cobra.Command{Use: "show", Short: "Show this server's identity", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		c, _, err := a.settings()
		if err != nil {
			return err
		}
		if c.Server.Name == "" {
			return errors.New("this server has no name yet; run: snapback server init <name>")
		}
		fmt.Fprintln(a.out, storage.ServerDir(c.Server))
		if a.eng.IdentityChanged(c) {
			a.warn("this machine is not the one Snapback was set up on, so nothing is pruned.\n" +
				"  If it is a copy of a server that still runs: snapback server new-identity\n" +
				"  If it took the place of that server:         snapback server keep-identity")
		}
		return nil
	}}
	initCmd := &cobra.Command{Use: "init <name>", Short: "Name this server", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		return change("This server is %s", func(c *config.Config) error {
			if c.Server.Name != "" {
				return fmt.Errorf("this server is already %s; a new name starts a new, empty backup folder: snapback server new-identity <name>", storage.ServerDir(c.Server))
			}
			return engine.SetupIdentity(c, args[0])
		})
	}}
	fresh := &cobra.Command{Use: "new-identity [name]", Short: "Start a new backup folder, for a copied server", Args: cobra.MaximumNArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		return change("This server is now %s; earlier backups stay in the old folder", func(c *config.Config) error {
			return engine.SetupIdentity(c, append(args, c.Server.Name)[0])
		})
	}}
	keep := &cobra.Command{Use: "keep-identity", Short: "Keep the identity after moving to a new machine", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		return change("This machine is %s", func(c *config.Config) error { engine.KeepIdentity(c); return nil })
	}}
	var yes bool
	adopt := &cobra.Command{Use: "adopt <server>", Short: "Continue the backups of a server that is gone", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if err := a.confirm(c.Context(), yes, "Is "+args[0]+" gone for good? Two servers with one identity would prune each other's backups."); err != nil {
			return err
		}
		return change("This server now continues %s", func(c *config.Config) error { return engine.Adopt(c, args[0]) })
	}}
	adopt.Flags().BoolVar(&yes, "yes", false, "the old server is gone; do not ask")
	return group("server", "Manage this server's identity", show, initCmd, fresh, keep, adopt)
}

// bundle is an exported settings file.
type bundle struct {
	config.Config
	Secrets *config.Secrets `toml:"secrets,omitempty"`
}

func (a *app) configCmd() *cobra.Command {
	show := &cobra.Command{Use: "show", Short: "Print the settings, without secrets", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		c, _, err := a.settings()
		if err != nil {
			return err
		}
		b, err := toml.Marshal(c)
		if err == nil {
			_, err = fmt.Fprint(a.out, a.eng.Redactor.String(string(b)))
		}
		return err
	}}
	var withSecrets, yes bool
	exportPassword := &secretFlags{name: "password", what: "password for the file"}
	export := &cobra.Command{Use: "export <file>", Short: "Save the settings in a file", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		return a.configExport(c.Context(), args[0], withSecrets, exportPassword)
	}}
	export.Flags().BoolVar(&withSecrets, "with-secrets", false, "include passwords and keys, and encrypt the file")
	exportPassword.add(export)
	importPassword := &secretFlags{name: "password", what: "password of the file"}
	load := &cobra.Command{Use: "import <file>", Short: "Load settings from an exported file", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		return a.configImport(c.Context(), args[0], importPassword, yes)
	}}
	importPassword.add(load)
	load.Flags().BoolVar(&yes, "yes", false, "replace the present settings without asking")
	return group("config", "Show, export and import settings", show, export, load)
}

func (a *app) configExport(ctx context.Context, file string, withSecrets bool, password *secretFlags) error {
	c, s, err := a.settings()
	if err != nil {
		return err
	}
	if exists(file) {
		return fmt.Errorf("%s exists; choose another name", file)
	}
	out := bundle{Config: c}
	if withSecrets {
		out.Secrets = &s
	}
	text, err := toml.Marshal(out)
	if err != nil {
		return err
	}
	if withSecrets {
		pw, err := password.get(ctx, a)
		if err != nil {
			return err
		}
		lock, err := crypt.PasswordLocker(pw)
		if err != nil {
			return err
		}
		var b bytes.Buffer
		w, err := lock.Wrap(&b)
		if err != nil {
			return err
		}
		if _, err = w.Write(text); err == nil {
			err = w.Close()
		}
		if err != nil {
			return err
		}
		text = b.Bytes()
	}
	if err := config.WriteFile(file, text); err != nil {
		return err
	}
	a.say("Saved the settings in %s", file)
	return nil
}

func (a *app) configImport(ctx context.Context, file string, password *secretFlags, yes bool) error {
	text, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if bytes.HasPrefix(text, []byte("age-encryption.org/")) {
		pw, err := password.get(ctx, a)
		if err != nil {
			return err
		}
		o, err := crypt.PasswordOpener(pw)
		if err != nil {
			return err
		}
		r, err := o.Open(bytes.NewReader(text))
		if err != nil {
			return err
		}
		if text, err = io.ReadAll(r); err != nil {
			return err
		}
	}
	var in bundle
	if err := toml.NewDecoder(bytes.NewReader(text)).DisallowUnknownFields().Decode(&in); err != nil {
		return fmt.Errorf("%s is not a Snapback settings file", file)
	}
	if in.Version > config.CurrentVersion {
		return fmt.Errorf("%s was written by a newer Snapback", file)
	}
	if err := in.Config.Validate(); err != nil {
		return err
	}
	if _, _, err := a.settings(); err == nil {
		if err := a.confirm(ctx, yes, "Replace the present settings?"); err != nil {
			return err
		}
	} else if !errors.Is(err, config.ErrNoConfig) {
		return err
	}
	err = a.eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		*c = in.Config
		if in.Secrets != nil {
			s.Replace(*in.Secrets)
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.say("Loaded the settings from %s", file)
	if in.Secrets == nil {
		a.warn("the file has no passwords or keys; check with: snapback test")
	}
	return a.applySchedule(ctx)
}

var notName = regexp.MustCompile(`[^a-z0-9]+`)

func hostName() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	h = strings.Trim(notName.ReplaceAllString(h, "-"), "-")
	if !config.ValidName(h) {
		return "server"
	}
	return h
}

func (a *app) importV1Cmd() *cobra.Command {
	var file string
	var activate bool
	password := &secretFlags{name: "backup-password", what: "backup password"}
	c := &cobra.Command{Use: "import-v1", Short: "Take over the settings of Snapback v1", Args: cobra.NoArgs}
	c.Flags().StringVar(&file, "config", "", "the v1 config.conf, when it is not in its usual place")
	c.Flags().BoolVar(&activate, "activate", false, "after a good test, run the new job instead of v1")
	password.add(c)
	c.RunE = func(c *cobra.Command, _ []string) error { return a.importV1(c.Context(), file, activate, password) }
	return c
}

func (a *app) importV1(ctx context.Context, file string, activate bool, password *secretFlags) error {
	c, _, err := a.settings()
	if err != nil && !errors.Is(err, config.ErrNoConfig) {
		return err
	}
	j, imported := c.Jobs[v1.JobName]
	switch {
	case imported && (j.Enabled || j.V1Prefix == ""):
		return fmt.Errorf("job %s exists already, so v1 was not imported", v1.JobName)
	case imported && !activate:
		return fmt.Errorf("v1 is already imported as job %s; go on with: snapback import-v1 --activate", v1.JobName)
	}
	found, err := v1.Detect(ctx, a.eng.Paths, a.eng.Runner)
	if err != nil {
		return err
	}
	if found == nil {
		if file == "" {
			return fmt.Errorf("no Snapback v1 settings found in %s; name the file with --config", a.eng.Paths.ConfigDir)
		}
		found = &v1.Found{}
	}
	if file != "" {
		found.ConfigPath = file
	}
	if imported {
		return a.takeOver(ctx, *found, activate)
	}
	in, err := v1.Import(ctx, found.ConfigPath, a.eng.Runner)
	if err != nil {
		return err
	}
	a.eng.Redactor.Add(in.Secrets.All()...)
	ch := change{job: in.Job}
	if found.Schedule != "" {
		if _, err := config.ParseSchedule(found.Schedule); err != nil {
			a.warn("the v1 schedule %q was left out", found.Schedule)
		} else {
			ch.job.Schedule = found.Schedule
		}
	}
	if in.NeedsPassword {
		if err := a.v1Password(ctx, &ch, password); err != nil {
			return err
		}
	} else {
		ch.password = in.Secrets.Passwords[v1.JobName][0]
	}
	ch.job.Encryption.Saved = true
	if err := a.saveV1(in, ch); err != nil {
		return err
	}
	for _, w := range in.Warnings {
		a.warn("%s", w)
	}
	return a.takeOver(ctx, *found, activate)
}

func (a *app) takeOver(ctx context.Context, found v1.Found, activate bool) error {
	if !a.runChecks(ctx, v1.JobName, true) {
		return fmt.Errorf("the settings are imported, but the test failed; v1 stays in charge. Correct them with: snapback job edit %s", v1.JobName)
	}
	if !activate {
		a.say("The v1 settings are imported as job %s. v1 stays in charge until you run: snapback import-v1 --activate", v1.JobName)
		return nil
	}
	return a.activateV1(ctx, found)
}

func (a *app) v1Password(ctx context.Context, ch *change, password *secretFlags) error {
	if password.given() {
		text, err := password.read(a)
		if err == nil && text == "" {
			err = errors.New("the backup password is empty")
		}
		ch.password = text
		return err
	}
	if !a.tty {
		return usage("v1 had no ZIP password and v2 needs a backup password; use --backup-password-file. v1 stays in charge")
	}
	if err := a.newPassword(ch); err != nil {
		return err
	}
	ok, err := ch.prove(ctx)
	if err == nil && !ok {
		err = errors.New("nothing was imported; v1 stays in charge")
	}
	return err
}

func (a *app) saveV1(in v1.Imported, ch change) error {
	return a.eng.Store.Update(func(c *config.Config, s *config.Secrets) error {
		if c.Server.Name == "" {
			if err := engine.SetupIdentity(c, hostName()); err != nil {
				return err
			}
		}
		put(&c.Destinations, map[string]config.Destination{v1.DestinationName: in.Destination})
		put(&c.Jobs, map[string]config.Job{v1.JobName: ch.job})
		put(&s.Databases, in.Secrets.Databases)
		s.AddPassword(v1.JobName, ch.password)
		put(&s.V1Zip, in.Secrets.V1Zip)
		put(&s.Webhooks, in.Secrets.Webhooks)
		if in.Channel.Name != "" {
			c.Notify = append(slices.DeleteFunc(c.Notify, func(o config.Channel) bool { return o.Name == in.Channel.Name }), in.Channel)
		}
		return nil
	})
}

func (a *app) activateV1(ctx context.Context, f v1.Found) error {
	c, _, err := a.settings()
	if err != nil {
		return err
	}
	j := c.Jobs[v1.JobName]
	if !j.Encryption.Saved {
		return fmt.Errorf("nobody has proved yet that the backup password is saved; make one with: snapback job edit %s --encryption password", v1.JobName)
	}
	if f.CronLine != "" && j.Schedule == "" {
		return fmt.Errorf("v1 runs on a schedule, but job %s has none; set it with: snapback job edit %s --schedule \"0 2 * * *\". v1 stays in charge", v1.JobName, v1.JobName)
	}
	enable := func(on bool) error {
		return a.changeJob(v1.JobName, func(j *config.Job) error { j.Enabled = on; return nil })
	}
	if err := enable(true); err != nil {
		return err
	}
	if err := a.applySchedule(ctx); err != nil {
		return errors.Join(err, enable(false), errors.New("v1 stays in charge"))
	}
	if err := v1.RemoveCronLine(ctx, f, a.eng.Runner); err != nil {
		return fmt.Errorf("the new job is active, but the v1 line is still in the crontab; remove it with: crontab -e: %w", err)
	}
	old := f.ConfigPath + ".v1"
	if err := os.Chmod(f.ConfigPath, 0o600); err != nil {
		return err
	}
	if err := os.Rename(f.ConfigPath, old); err != nil {
		return err
	}
	a.say("Job %s has taken over from v1. The old settings are kept in %s", v1.JobName, old)
	if j.Schedule == "" {
		a.warn("v1 had no cron line, so the job has no schedule; set one with: snapback job edit %s --schedule \"0 2 * * *\"", v1.JobName)
	}
	return nil
}
