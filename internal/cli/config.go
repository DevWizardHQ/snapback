package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/runner"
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
		for _, name := range manage.Sorted(c.Destinations) {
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
		return a.m.RemoveDestination(args[0])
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
	err = a.m.SaveDestination(ctx, name, d, keys)
	if err == nil {
		a.say("Destination %s works and is saved", name)
	}
	return err
}

func (a *app) notifyCmd() *cobra.Command {
	var ch config.Channel
	secrets := map[string]*secretFlags{
		"url":      {name: "url", what: "webhook address"},
		"token":    {name: "token", what: "bot token"},
		"password": {name: "password", what: "mail password"},
	}
	add := &cobra.Command{Use: "add <name>", Short: "Add a channel, after sending a test message", Args: cobra.ExactArgs(1)}
	fl := add.Flags()
	fl.StringVar(&ch.Type, "type", "", strings.Join(config.ChannelTypes, ", "))
	fl.StringVar(&ch.Chat, "chat", "", "telegram: number of the chat, or @name of a channel")
	fl.StringVar(&ch.Host, "host", "", "email: mail server, such as smtp.example.com")
	fl.IntVar(&ch.Port, "port", 0, "email: port; 0 is the usual one")
	fl.StringVar(&ch.Security, "security", "starttls", "email: starttls, tls or none")
	fl.StringVar(&ch.User, "user", "", "email: user to sign in with; empty when none is needed")
	fl.StringVar(&ch.From, "from", "", "email: address of the sender")
	fl.StringArrayVar(&ch.To, "to", nil, "email: address of a receiver (repeatable)")
	for _, name := range []string{"url", "token", "password"} {
		secrets[name].add(add)
	}
	add.RunE = func(c *cobra.Command, args []string) error {
		ch.Name = args[0]
		what, own := "url", []string{"type"}
		switch ch.Type {
		case "telegram":
			what, own = "token", append(own, "chat")
		case "email":
			what, own = "password", append(own, "host", "port", "security", "user", "from", "to")
		}
		if ch.Type != "email" {
			ch.Security = ""
		}
		var wrong error
		c.Flags().Visit(func(f *pflag.Flag) {
			if !slices.Contains(own, f.Name) && f.Name != what+"-file" && f.Name != what+"-stdin" {
				wrong = usage("--%s does not go with --type %s", f.Name, ch.Type)
			}
		})
		if err := (config.Config{Notify: []config.Channel{ch}}).Validate(); err != nil {
			return usage("%v", err)
		}
		if wrong != nil {
			return wrong
		}
		text := ""
		if ch.Type != "email" || ch.User != "" {
			var err error
			if text, err = secrets[what].get(c.Context(), a); err != nil {
				return err
			}
		}
		err := a.m.SaveChannel(c.Context(), ch, text)
		if err == nil {
			a.say("Notification %s is saved; a test message was sent", ch.Name)
		}
		return err
	}
	list := &cobra.Command{Use: "list", Short: "List channels", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		c, _, err := a.settings()
		for _, ch := range c.Notify {
			fmt.Fprintln(a.out, strings.TrimSpace(ch.Name+"  "+ch.Type+"  "+ch.Where()))
		}
		return err
	}}
	remove := &cobra.Command{Use: "remove <name>", Short: "Remove a channel", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		return a.m.RemoveChannel(args[0])
	}}
	return group("notify", "Manage notifications", list, add, remove)
}

func (a *app) serverCmd() *cobra.Command {
	change := func(done string, f func(*config.Config) error) error {
		folder, err := a.m.SetServer(f)
		if err == nil {
			a.say(done, folder)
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
	var withSecrets, yes, allow bool
	exportPassword := &secretFlags{name: "password", what: "password for the file"}
	export := &cobra.Command{Use: "export <file>", Short: "Save the settings in a file", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		return a.configExport(c.Context(), args[0], withSecrets, exportPassword)
	}}
	export.Flags().BoolVar(&withSecrets, "with-secrets", false, "include passwords and keys, and encrypt the file")
	exportPassword.add(export)
	importPassword := &secretFlags{name: "password", what: "password of the file"}
	load := &cobra.Command{Use: "import <file>", Short: "Load settings from an exported file", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		return a.configImport(c.Context(), args[0], importPassword, yes, allow)
	}}
	importPassword.add(load)
	load.Flags().BoolVar(&yes, "yes", false, "replace the present settings without asking")
	load.Flags().BoolVar(&allow, "allow-commands", false, "accept the commands in the file, which will run on this server")
	return group("config", "Show, export and import settings", show, export, load)
}

func (a *app) configExport(ctx context.Context, file string, withSecrets bool, password *secretFlags) error {
	if _, _, err := a.settings(); err != nil {
		return err
	}
	if exists(file) {
		return fmt.Errorf("%s exists; choose another name", file)
	}
	pw := ""
	if withSecrets {
		var err error
		if pw, err = password.get(ctx, a); err != nil {
			return err
		}
		if pw == "" {
			return errors.New("the password for the file is empty")
		}
	}
	if err := a.m.Export(file, pw); err != nil {
		return err
	}
	a.say("Saved the settings in %s", file)
	return nil
}

func (a *app) configImport(ctx context.Context, file string, password *secretFlags, yes, allow bool) error {
	in, err := a.m.ReadExport(file, "")
	if errors.Is(err, manage.ErrLocked) {
		pw, perr := password.get(ctx, a)
		if perr != nil {
			return perr
		}
		in, err = a.m.ReadExport(file, pw)
	}
	if err != nil {
		return err
	}
	if _, _, err := a.settings(); err == nil {
		if err := a.confirm(ctx, yes, "Replace the present settings?"); err != nil {
			return err
		}
	} else if !errors.Is(err, config.ErrNoConfig) {
		return err
	}
	if list := a.m.NewCommands(in); len(list) > 0 && !allow {
		fmt.Fprintf(a.errOut, "The file brings commands that will run on this server:\n  %s\n", runner.CleanLines(strings.Join(list, "\n  ")))
		if !a.tty {
			return usage("read these commands, and add --allow-commands to accept them")
		}
		if err := a.confirm(ctx, false, "Accept them?"); err != nil {
			return err
		}
	}
	err = a.m.Load(ctx, in)
	if manage.Saved(err) {
		a.say("Loaded the settings from %s", file)
		if in.Secrets == nil {
			a.warn("the file has no passwords or keys; check with: snapback test")
		}
	}
	return err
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
	in, err := a.m.FindV1(ctx, file)
	if err != nil {
		return err
	}
	if in == nil {
		return fmt.Errorf("no Snapback v1 settings found in %s; name the file with --config", a.eng.Paths.ConfigDir)
	}
	if in.Taken {
		if !activate {
			return fmt.Errorf("v1 is already imported as job %s; go on with: %s import-v1 --activate", v1.JobName, a.m.Command())
		}
		return a.takeOver(ctx, in.Found, activate)
	}
	text := ""
	if in.Imported.NeedsPassword {
		if text, err = a.v1Password(ctx, password); err != nil {
			return err
		}
	}
	if err := a.m.SaveV1(ctx, in, text); err != nil {
		return err
	}
	for _, w := range in.Imported.Warnings {
		a.warn("%s", w)
	}
	return a.takeOver(ctx, in.Found, activate)
}

func (a *app) takeOver(ctx context.Context, found v1.Found, activate bool) error {
	if !a.runChecks(ctx, v1.JobName, true) {
		return fmt.Errorf("the settings are imported, but the test failed; v1 stays in charge. Correct them with: %s job edit %s", a.m.Command(), v1.JobName)
	}
	if !activate {
		a.say("The v1 settings are imported as job %s. v1 stays in charge until you run: %s import-v1 --activate", v1.JobName, a.m.Command())
		return nil
	}
	beside := a.m.Command() != "snapback"
	old, err := a.m.ActivateV1(ctx, found)
	if err != nil {
		return err
	}
	a.say("Job %s has taken over from v1. The old settings are kept in %s", v1.JobName, old)
	if beside {
		a.say("The command snapback starts this version now")
	}
	if c, _, err := a.settings(); err == nil && c.Jobs[v1.JobName].Schedule == "" {
		a.warn("v1 had no cron line, so the job has no schedule; set one with: snapback job edit %s --schedule \"0 2 * * *\"", v1.JobName)
	}
	return nil
}

func (a *app) v1Password(ctx context.Context, password *secretFlags) (string, error) {
	if password.given() {
		text, err := password.read(a)
		if err == nil && text == "" {
			err = errors.New("the backup password is empty")
		}
		return text, err
	}
	if !a.tty {
		return "", usage("v1 had no ZIP password and v2 needs a backup password; use --backup-password-file. v1 stays in charge")
	}
	ch := change{}
	if err := a.newPassword(&ch); err != nil {
		return "", err
	}
	proof, err := ch.prove(ctx)
	if errors.Is(err, manage.ErrNotProven) {
		err = errors.New("nothing was imported; v1 stays in charge")
	}
	return proof, err
}
