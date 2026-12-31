package ui

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manage"
)

var errAddress = errors.New("the address starts with https://")

// unset turns "there are no settings yet" into no error.
func unset(err error) error {
	if errors.Is(err, config.ErrNoConfig) {
		return nil
	}
	return err
}

// action is a key of a list. It gets the ID of the selected row.
type action struct {
	key, label string
	row        bool // needs a selected row
	do         func(id string) tea.Cmd
}

// list is a table of things with keys for them.
type list struct {
	u       *env
	title   string
	empty   string
	head    []string
	rows    func(config.Config) []row
	actions []action
	table   table
	err     error
}

func (l *list) Title() string { return l.title }
func (l *list) Leave() string { return "" }

func (l *list) Init() tea.Cmd {
	c, _, _, err := l.u.m.Settings()
	if l.err = unset(err); l.err == nil {
		l.table.head = l.head
		l.table.set(l.rows(c))
	}
	return nil
}

func (l *list) Update(msg tea.Msg) (screen, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || l.table.key(k.String()) {
		return l, nil
	}
	r := l.table.selected()
	for _, a := range l.actions {
		switch {
		case a.key != k.String():
		case r != nil:
			return l, a.do(r.id)
		case !a.row:
			return l, a.do("")
		}
	}
	return l, nil
}

func (l *list) Keys() []key.Binding {
	var out []key.Binding
	for _, a := range l.actions {
		if !a.row || l.table.selected() != nil {
			out = append(out, bind(a.key, a.label))
		}
	}
	return append(out, bind("esc", "Back"))
}

func (l *list) View(width, height int) string {
	switch {
	case l.err != nil:
		return "\n" + wrap(bad(l.u.text(l.err)), width, "   ")
	case len(l.table.rows) == 0:
		return "\n" + wrap(l.empty, width, "   ")
	}
	return "\n" + l.table.view(width, height-1)
}

func newSettings(u *env) screen {
	open := map[string]func() screen{
		"destinations":  func() screen { return newDestinations(u) },
		"notifications": func() screen { return newNotifications(u) },
		"server":        func() screen { return newServer(u) },
		"export":        func() screen { return newExport(u) },
		"import":        func() screen { return newImport(u) },
		"others":        func() screen { return newOthers(u) },
	}
	return &list{u: u, title: "Settings", rows: func(config.Config) []row {
		return []row{
			{id: "destinations", cells: []string{"Destinations", faint.Render("where backups are stored")}},
			{id: "notifications", cells: []string{"Notifications", faint.Render("Slack, Discord or a webhook")}},
			{id: "server", cells: []string{"Server", faint.Render("the name of this server's backup folder")}},
			{id: "export", cells: []string{"Export settings", faint.Render("one encrypted file with everything")}},
			{id: "import", cells: []string{"Import settings", faint.Render("from such a file")}},
			{id: "others", cells: []string{"Backups of other servers", faint.Render("in the same storage")}},
		}
	}, actions: []action{{"enter", "Open", true, func(id string) tea.Cmd { return push(open[id]()) }}}}
}

func newDestinations(u *env) screen {
	return &list{u: u, title: "Settings › Destinations", head: []string{"NAME", "TYPE", "BUCKET", "FOLDER"},
		empty: "No destinations yet. A destination is the storage your backups go to.",
		rows: func(c config.Config) []row {
			var out []row
			for _, name := range manage.Sorted(c.Destinations) {
				d := c.Destinations[name]
				kind := "S3 " + d.Provider
				if d.Type == "rclone" {
					kind = "rclone " + d.Remote
				}
				out = append(out, row{id: name, cells: []string{name, clean(strings.TrimSpace(kind)), clean(d.Bucket), clean(d.Path)}})
			}
			return out
		},
		actions: []action{
			{"enter", "Edit", true, func(id string) tea.Cmd { return push(newDestination(u, id, nil)) }},
			{"n", "Add", false, func(string) tea.Cmd { return push(newDestination(u, "", nil)) }},
			{"x", "Remove", true, func(id string) tea.Cmd {
				return ask("Remove destination "+id+"? Its backups stay there.", "Remove", act(u, "Removing…", func(context.Context) (string, error) {
					return "Destination " + id + " was removed", u.m.RemoveDestination(id)
				}, nil))
			}},
		}}
}

type provider struct {
	id, label, name  string // name is what rclone calls it
	endpoint, region string // examples; "" when not needed
}

var providers = []provider{
	{"aws", "Amazon S3", "AWS", "", "eu-central-1"},
	{"r2", "Cloudflare R2", "Cloudflare", "https://ACCOUNT-ID.r2.cloudflarestorage.com", ""},
	{"b2", "Backblaze B2", "Other", "https://s3.us-west-004.backblazeb2.com", ""},
	{"do", "DigitalOcean Spaces", "DigitalOcean", "https://fra1.digitaloceanspaces.com", ""},
	{"wasabi", "Wasabi", "Wasabi", "https://s3.eu-central-1.wasabisys.com", ""},
	{"minio", "MinIO", "Minio", "http://localhost:9000", ""},
	{"other", "Other", "Other", "https://s3.example.com", "us-east-1"},
}

func providerOf(d config.Destination) provider {
	if strings.Contains(d.Endpoint, "backblazeb2.com") {
		return providers[2]
	}
	for _, p := range providers {
		if d.Provider == p.name && p.id != "b2" {
			return p
		}
	}
	if d.Provider == "" {
		return providers[0]
	}
	return provider{"kept", "Other: " + clean(d.Provider), d.Provider, "https://s3.example.com", "us-east-1"}
}

type destinationValues struct {
	Name     string
	Provider string
	D        config.Destination
	Keys     config.S3Keys
}

// newDestination adds a destination, or changes the one with this name. done may be nil.
func newDestination(u *env, name string, done func(name string) tea.Cmd) screen {
	c, sec, _, _ := u.m.Settings()
	old := c.Destinations[name]
	v := &destinationValues{Name: name, D: old, Provider: "aws"}
	v.Keys.AccessKeyID = sec.S3[name].AccessKeyID
	choices := slices.Clone(providers)
	if name != "" && old.Type == "s3" {
		p := providerOf(old)
		v.Provider = p.id
		if p.id == "kept" {
			choices = append(choices, p)
		}
	}
	if name == "" {
		v.D.Type = "s3"
	}
	chosen := func() provider {
		return choices[slices.IndexFunc(choices, func(p provider) bool { return p.id == v.Provider })]
	}
	result := func() config.Destination {
		d := v.D
		for _, s := range []*string{&d.Bucket, &d.Path, &d.Endpoint, &d.Region, &d.Remote} {
			*s = strings.TrimSpace(*s)
		}
		d.Path, d.Remote = strings.Trim(d.Path, "/"), strings.TrimSuffix(d.Remote, ":")
		if d.Type == "rclone" {
			d.Provider, d.Region, d.Endpoint = "", "", ""
			return d
		}
		p := chosen()
		if d.Provider, d.Remote = p.name, ""; p.endpoint == "" {
			d.Endpoint = ""
		}
		if p.region == "" && p.id != providerOf(old).id {
			d.Region = ""
		}
		return d
	}
	moved := func() string {
		d := result()
		if name == "" || d.Bucket == old.Bucket && d.Path == old.Path && d.Endpoint == old.Endpoint && d.Remote == old.Remote {
			return ""
		}
		return "This is another place than before: its backups will no longer be listed or pruned. Go on?"
	}
	save := func() job {
		d, keys := result(), config.S3Keys{}
		if d.Type == "s3" {
			keys = config.S3Keys{AccessKeyID: strings.TrimSpace(v.Keys.AccessKeyID), SecretAccessKey: strings.TrimSpace(v.Keys.SecretAccessKey)}
			if keys.SecretAccessKey == "" {
				keys.SecretAccessKey = sec.S3[name].SecretAccessKey
			}
		}
		name := v.Name
		return only(func(ctx context.Context) error { return u.m.SaveDestination(ctx, name, d, keys) })
	}
	remote := func() bool { return v.D.Type == "rclone" }
	s3 := func() bool { return !remote() }
	folder := func() huh.Field {
		return input("Folder", "in the bucket; may stay empty", &v.D.Path, nil)
	}
	title := "New destination"
	if name != "" {
		title = "Destination " + name
	}
	if done == nil {
		done = func(string) tea.Cmd { return pop() }
	}
	return newForm(u, title, v, []page{
		{skip: func() bool { return name != "" }, fields: one(func() huh.Field {
			return input("Name", "for you, such as main or offsite", &v.Name, newName(func(s string) bool { _, ok := c.Destinations[s]; return ok }))
		})},
		{skip: func() bool { return name != "" }, fields: one(func() huh.Field {
			return pick("Where are the backups stored?", "", &v.D.Type,
				huh.NewOption("S3 storage (Amazon, Cloudflare R2, Backblaze and others)", "s3"),
				huh.NewOption("A remote that rclone on this server knows already", "rclone"))
		})},
		{skip: remote, fields: one(func() huh.Field {
			var options []huh.Option[string]
			for _, p := range choices {
				options = append(options, huh.NewOption(p.label, p.id))
			}
			return pick("Provider", "", &v.Provider, options...)
		})},
		{skip: remote, warn: moved, fields: func() []huh.Field {
			p := chosen()
			out := []huh.Field{input("Bucket", "it must exist already", &v.D.Bucket, required("the bucket")), folder()}
			if p.region != "" {
				out = append(out, input("Region", "such as "+p.region, &v.D.Region, nil))
			}
			if p.endpoint != "" {
				out = append(out, input("Endpoint", "such as "+p.endpoint, &v.D.Endpoint, required("the endpoint")))
			}
			return out
		}},
		{skip: remote, busy: "Testing " + v.Name + "…", check: save, fields: func() []huh.Field {
			about, need := "", required("the secret key")
			if name != "" {
				about, need = "leave empty to keep the saved one", nil
			}
			return []huh.Field{input("Access key ID", "", &v.Keys.AccessKeyID, required("the key ID")),
				secret("Secret access key", about, &v.Keys.SecretAccessKey, need)}
		}},
		{skip: s3, warn: moved, busy: "Testing…", check: save, fields: func() []huh.Field {
			return []huh.Field{input("Remote", "its name in rclone's configuration", &v.D.Remote, required("the remote")),
				input("Bucket", "or the first folder, when this remote has no buckets", &v.D.Bucket, required("the bucket")), folder()}
		}},
	}, func() tea.Cmd { return done(v.Name) })
}

func newNotifications(u *env) screen {
	return &list{u: u, title: "Settings › Notifications", head: []string{"NAME", "TYPE", "TO"},
		empty: "No notifications yet. Without one, a failed backup shows only here and in the log.",
		rows: func(c config.Config) []row {
			var out []row
			for _, ch := range c.Notify {
				out = append(out, row{id: ch.Name, cells: []string{ch.Name, ch.Type, clean(ch.Where())}})
			}
			return out
		},
		actions: []action{
			{"enter", "Edit", true, func(id string) tea.Cmd { return push(newChannel(u, id)) }},
			{"n", "Add", false, func(string) tea.Cmd { return push(newChannel(u, "")) }},
			{"x", "Remove", true, func(id string) tea.Cmd {
				return ask("Remove notification "+id+"?", "Remove", act(u, "Removing…", func(context.Context) (string, error) {
					return "Notification " + id + " was removed", u.m.RemoveChannel(id)
				}, nil))
			}},
		}}
}

func addresses(s string) (out []string) {
	for _, a := range strings.Split(s, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func newChannel(u *env, name string) screen {
	c, sec, _, _ := u.m.Settings()
	at := func(s string) int {
		return slices.IndexFunc(c.Notify, func(ch config.Channel) bool { return ch.Name == s })
	}
	v := &struct {
		Channel config.Channel
		Address string
		Port    string
		To      string
	}{Channel: config.Channel{Name: name, Type: "slack", Security: "starttls"}}
	title, about := "New notification", "a test message is sent before it is saved"
	was := ""
	need := func(s string) error {
		if v.Channel.Type == was {
			return nil
		}
		if !strings.HasPrefix(strings.TrimSpace(s), "http") {
			return errAddress
		}
		return nil
	}
	if i := at(name); name != "" && i >= 0 {
		v.Channel, title = c.Notify[i], "Notification "+name
		v.To, v.Port = strings.Join(v.Channel.To, ", "), ""
		if v.Channel.Port > 0 {
			v.Port = strconv.Itoa(v.Channel.Port)
		}
		if v.Channel.Security == "" {
			v.Channel.Security = "starttls"
		}
		was = v.Channel.Type
		about = "leave empty to keep the saved one"
	}
	is := func(kind string) bool { return v.Channel.Type == kind }
	save := func() job {
		secret, ch := strings.TrimSpace(v.Address), config.Channel{Name: v.Channel.Name, Type: v.Channel.Type}
		switch ch.Type {
		case "telegram":
			ch.Chat = strings.TrimSpace(v.Channel.Chat)
		case "email":
			ch.Host, ch.Port, ch.Security = strings.TrimSpace(v.Channel.Host), toInt(v.Port), v.Channel.Security
			ch.User, ch.From, ch.To = strings.TrimSpace(v.Channel.User), strings.TrimSpace(v.Channel.From), addresses(v.To)
		}
		if secret == "" && ch.Type == was {
			secret = sec.Webhooks[name]
		}
		return only(func(ctx context.Context) error { return u.m.SaveChannel(ctx, ch, secret) })
	}
	return newForm(u, title, v, []page{
		{skip: func() bool { return name != "" }, fields: one(func() huh.Field {
			return input("Name", "for you, such as team", &v.Channel.Name, newName(func(s string) bool { return at(s) >= 0 }))
		})},
		{fields: one(func() huh.Field {
			return pick("Where should failures be reported?", "", &v.Channel.Type, huh.NewOption("Slack", "slack"),
				huh.NewOption("Discord", "discord"), huh.NewOption("Telegram", "telegram"), huh.NewOption("Email", "email"), huh.NewOption("Another address that takes JSON", "webhook"))
		})},
		{busy: "Sending a test message…", skip: func() bool { return is("telegram") || is("email") }, check: save, fields: one(func() huh.Field {
			return secret("Address of the webhook", about, &v.Address, need)
		})},
		{busy: "Sending a test message…", skip: not(func() bool { return is("telegram") }), check: save, info: func() string {
			return "Make a bot with @BotFather in Telegram, then write to it or add it to your group."
		}, fields: func() []huh.Field {
			return []huh.Field{
				secret("Bot token", cmp.Or(map[bool]string{true: about}[is(was)], "from @BotFather"), &v.Address, func(s string) error {
					if s == "" && is(was) {
						return nil
					}
					return required("the token")(s)
				}),
				input("Chat", "its number, or @ and the name of a channel", &v.Channel.Chat, required("the chat"))}
		}},
		{skip: not(func() bool { return is("email") }), fields: func() []huh.Field {
			return []huh.Field{
				input("Mail server", "such as smtp.example.com", &v.Channel.Host, required("the mail server")),
				pick("How is the connection encrypted?", "", &v.Channel.Security, huh.NewOption("STARTTLS, usually port 587", "starttls"),
					huh.NewOption("TLS, usually port 465", "tls"), huh.NewOption("Not at all, for a server without a password", "none")),
				input("Port", "empty means the usual one", &v.Port, number(true, 65535))}
		}},
		{busy: "Sending a test message…", skip: not(func() bool { return is("email") }), check: save, fields: func() []huh.Field {
			return []huh.Field{
				input("From", "address of the sender", &v.Channel.From, required("the sender")),
				input("To", "one or more addresses, with commas between them", &v.To, required("a receiver")),
				input("User", "empty when the mail server asks for none", &v.Channel.User, nil),
				secret("Password", cmp.Or(map[bool]string{true: about}[is(was)], "empty when there is none"), &v.Address, nil)}
		}},
	}, func() tea.Cmd { return pop() })
}
