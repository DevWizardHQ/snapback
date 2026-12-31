package ui

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

// toDatabases fills a new job up to the list of databases.
func toDatabases(u *uiTest, name string) *uiTest {
	u.t.Helper()
	u.press("n").wait("Name").typeText(name).press("enter").wait("What should be backed up?").press("enter")
	u.wait("MariaDB").press("enter").wait("Host", "localhost").press("enter", "enter").typeText("bob").press("enter").typeText("db-secret").press("enter")
	return u.wait("Which databases?")
}

// toEncryption goes on from there.
func toEncryption(u *uiTest) *uiTest {
	u.t.Helper()
	u.press("enter").wait("shop").press("space", "enter").wait("Where to?").press("enter")
	return u.wait("How often?").press("enter").wait("Time", "02:00").press("enter").wait("Without the password or key nobody can ever open these backups, not even you.")
}

// toSecret goes on from the encryption to the new secret.
func toSecret(u *uiTest) *uiTest {
	u.t.Helper()
	u.press("enter").wait("Newest").press("enter", "enter", "enter", "enter", "enter").wait("Size limit").press("enter", "enter")
	return u.wait("Save this job?").press("enter")
}

func (u *uiTest) password(job string) string {
	_, s := u.w.Settings()
	if len(s.Passwords[job]) == 0 {
		return ""
	}
	return s.Passwords[job][0]
}

func TestNewDatabaseJob(t *testing.T) {
	u := shopUI(t)
	toSecret(toEncryption(toDatabases(u, "blog")))
	u.wait("Backup password of job blog", u.password("blog"))
	if u.job("blog").Enabled {
		t.Error("enabled before the proof")
	}
	u.paste(u.password("blog")).press("enter").wait("Job blog is saved and enabled", "✓ destination main", "b Run the first backup")
	j := u.job("blog")
	want := []config.Source{{Name: "db", Type: "mysql", Host: "localhost", User: "bob", Databases: []string{"shop"}}}
	if !j.Enabled || j.Schedule != "0 2 * * *" || !reflect.DeepEqual(j.Sources, want) || j.Retention != config.DefaultRetention() {
		t.Errorf("got %+v", j)
	}
	if _, s := u.w.Settings(); s.Databases["blog/db"] != "db-secret" {
		t.Error("the database password was not saved")
	}
	if !strings.Contains(u.w.Run.Crontab, "blog") {
		t.Errorf("crontab: %s", u.w.Run.Crontab)
	}
	u.press("b").wait("✓ complete backup blog_").press("enter").wait("2 jobs")
}

func TestNewFilesJob(t *testing.T) {
	u := shopUI(t)
	u.press("n").wait("Name").typeText("www").press("enter").wait("What should be backed up?").press("down", "enter")
	u.wait("Folder or file").typeText("relative").press("enter").wait("starts with /")
	for range len("relative") {
		u.press("backspace")
	}
	u.typeText(u.w.Files).press("enter").wait("Another one").typeText("/no/such/folder").press("enter").wait("does not exist now").press("y")
	u.wait("Another one").press("enter").wait("Leave out").typeText("*.log").press("enter").wait("*.log").press("enter", "enter")
	u.wait("Where to?").press("enter").wait("How often?").press("end", "enter")
	u.wait("not even you").press("down", "enter").wait("Password").typeText("my-own-password").press("enter").typeText("other").press("enter").wait("not the same")
	for range len("other") {
		u.press("backspace")
	}
	u.typeText("my-own-password")
	toSecret(u)
	u.wait("Job www is saved and enabled")
	j := u.job("www")
	if !reflect.DeepEqual(j.Sources, []config.Source{{Name: "files", Type: "files", Paths: []string{u.w.Files, "/no/such/folder"}, Exclude: []string{"*.log"}}}) ||
		!j.Enabled || j.Schedule != "" || u.password("www") != "my-own-password" {
		t.Errorf("got %+v", j)
	}
}

var privateKey = regexp.MustCompile(`AGE-SECRET-KEY-1[0-9A-Z]+`)

func TestNewKeyJob(t *testing.T) {
	u := shopUI(t)
	toEncryption(toDatabases(u, "blog")).press("down", "down")
	toSecret(u).wait("Private key of job blog", "cannot be shown again")
	key := privateKey.FindString(u.screen())
	u.paste(u.job("blog").Encryption.Recipient).press("enter").wait("That is the public key")
	for range 70 {
		u.press("backspace")
	}
	u.paste(key).press("enter").wait("Job blog is saved and enabled").never(key)
	if !u.job("blog").Enabled {
		t.Error("not enabled")
	}
	must(t, filepath.WalkDir(u.w.Home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if b, _ := os.ReadFile(path); strings.Contains(string(b), key) {
			t.Errorf("the private key is in %s", path)
		}
		return nil
	}))
}

func TestLeaveSecretScreen(t *testing.T) {
	u := shopUI(t)
	toSecret(toEncryption(toDatabases(u, "blog"))).wait("Backup password of job blog")
	u.press("esc").wait("stays disabled").press("y").wait("– password not confirmed", "press e")
	if u.job("blog").Enabled {
		t.Error("the job is enabled")
	}
	u.press("e").wait("I have the password").press("enter").typeText("wrong").press("enter").wait("That is not the password.")
	for range len("wrong") {
		u.press("backspace")
	}
	u.paste(u.password("blog")).press("enter").wait("Job blog is saved and enabled")
	if !u.job("blog").Enabled {
		t.Error("the job is not enabled")
	}
}

func TestLeaveKeyScreen(t *testing.T) {
	u := shopUI(t)
	toEncryption(toDatabases(u, "blog")).press("down", "down")
	toSecret(u).wait("Private key of job blog")
	old := privateKey.FindString(u.screen())
	u.press("esc").wait("stays disabled").press("y").wait("– key not confirmed")
	u.press("e").wait("I have the private key", "Make a new private key").press("down", "enter").wait("Private key of job blog")
	key := privateKey.FindString(u.screen())
	if key == old || key == "" {
		t.Fatalf("got %q", key)
	}
	u.paste(old).press("enter").wait("not the private key of this job")
	for range 80 {
		u.press("backspace")
	}
	u.paste(key).press("enter").wait("Job blog is saved and enabled")
	if manage.WrongKey(u.job("blog").Encryption.Recipient, key) != "" || !u.job("blog").Enabled {
		t.Errorf("got %+v", u.job("blog"))
	}
}

func TestSecretLineIsAlone(t *testing.T) {
	for _, text := range []string{"AGE-SECRET-KEY-1" + strings.Repeat("Q", 58), "abcdef-ghjkmn-pqrstu-vwxyz3"} {
		u := newUI(t, testkit.New(t), func(e *env) screen {
			return newSecret(e, "shop", text, true, func(string) string { return "" }, func(string) job { return nil }, func() tea.Cmd { return pop() })
		})
		if got := strings.TrimSpace(u.line(text)); got != text {
			t.Errorf("got %q", got)
		}
	}
}

func TestConnectionErrorStaysInForm(t *testing.T) {
	u := shopUI(t)
	u.w.DB.Fail["ping"] = errors.New("access denied for bob with db-secret")
	u.press("n").wait("Name").typeText("blog").press("enter").wait("What should be backed up?").press("enter").wait("MariaDB").press("enter")
	u.wait("Host").typeText(".example").press("enter").typeText("3307").press("enter").typeText("bob").press("enter").typeText("db-secret").press("enter")
	u.wait("access denied", "localhost.example", "3307", "bob")
	delete(u.w.DB.Fail, "ping")
	u.press("enter", "enter", "enter", "enter").wait("Which databases?")
	if c := u.w.DB.Conn; c.Host != "localhost.example" || c.Port != 3307 || c.Password != "db-secret" {
		t.Errorf("got %+v", c)
	}
}

func TestDatabaseNamesAreCleaned(t *testing.T) {
	name := "a\x1b[2Jb"
	w := testkit.New(t)
	w.DB.Data = map[string]string{name: "x"}
	setUp(t, w)
	u := newUI(t, w).wait("shop")
	toDatabases(u, "blog").press("enter").wait("a·[2Jb").press("space", "enter").wait("Where to?").press("enter").wait("How often?").press("enter", "enter")
	toSecret(u).wait("Backup password")
	if got := u.job("blog").Sources[0].Databases; !reflect.DeepEqual(got, []string{name}) {
		t.Errorf("got %q", got)
	}
}

func TestPickAllDatabases(t *testing.T) {
	u := shopUI(t)
	toDatabases(u, "blog").press("down", "enter").wait("Where to?").press("enter").wait("How often?").press("enter", "enter")
	toSecret(u).wait("Backup password")
	if s := u.job("blog").Sources[0]; !s.All || len(s.Databases) != 0 {
		t.Errorf("got %+v", s)
	}
}

func TestDestinationInsideJobForm(t *testing.T) {
	u := shopUI(t)
	toDatabases(u, "blog").press("enter", "space", "enter").wait("Where to?").press("down", "enter").wait("New destination").typeText("second").press("enter", "enter", "enter")
	u.wait("Bucket").typeText("b2").press("enter", "enter", "enter").wait("Access key ID").typeText("ID").press("enter").typeText("s3-secret").press("enter")
	u.wait("Where to?", "▸ second").press("enter").wait("Copies protect").press("enter").wait("How often?").press("enter", "enter")
	toSecret(u).wait("Backup password")
	if got := u.job("blog").Destinations; !reflect.DeepEqual(got, []string{"second"}) {
		t.Errorf("got %v", got)
	}
}

// part opens one part of job shop's settings.
func part(u *uiTest, name string) *uiTest {
	u.t.Helper()
	u.press("e").wait("Retention", "Encryption")
	for range 12 {
		if strings.Contains(u.line("▸"), "▸ "+name) {
			return u.press("enter")
		}
		u.press("down")
	}
	u.t.Fatalf("no part %s:\n%s", name, u.screen())
	return u
}

func TestEditOnlyRetention(t *testing.T) {
	u := shopUI(t)
	before, secrets := u.w.Settings()
	part(u, "Retention").wait("Newest").press("enter", "backspace").typeText("9").press("enter", "enter", "enter", "enter")
	u.wait("Size limit").press("enter").typeText("1.5").press("enter").wait("9 daily", "n Add")
	c, s := u.w.Settings()
	want := before.Jobs["shop"]
	want.Retention.Daily, want.Retention.MaxSizeMB = 9, 1536
	if !reflect.DeepEqual(c.Jobs["shop"], want) || !reflect.DeepEqual(s, secrets) {
		t.Errorf("got %+v, want %+v", c.Jobs["shop"], want)
	}
}

func TestEditEveryPartWithoutChange(t *testing.T) {
	u := shopUI(t)
	before, secrets := u.w.Settings()
	for name, enters := range map[string]int{"db": 7, "files": 4, "Destination": 1, "Schedule": 2, "Notifications": 1} {
		part(u, name)
		for range enters {
			u.press("enter")
		}
		u.wait("n Add").press("esc").wait("KEPT")
	}
	c, s := u.w.Settings()
	if !reflect.DeepEqual(c, before) || !reflect.DeepEqual(s, secrets) {
		t.Errorf("got %+v, want %+v", c, before)
	}
}

func TestAddAndRemoveSource(t *testing.T) {
	u := shopUI(t)
	u.press("e").wait("n Add").press("n").wait("What should be backed up?").press("down", "enter").wait("Name", "files-2").press("enter")
	u.wait("Folder or file").typeText(u.w.Files).press("enter", "enter").wait("Leave out").press("enter", "enter").wait("n Add", "files-2")
	if n := len(u.job("shop").Sources); n != 3 {
		t.Errorf("%d sources", n)
	}
	u.press("home", "x").wait("Remove db").press("y").gone("bob@localhost")
	if _, s := u.w.Settings(); len(u.job("shop").Sources) != 2 || len(s.Databases) != 0 {
		t.Errorf("got %+v, %+v", u.job("shop").Sources, s.Databases)
	}
}

func TestNewPasswordProvedFirst(t *testing.T) {
	u := shopUI(t)
	part(u, "Encryption").wait("not even you").press("enter").wait("Backup password of job shop").press("esc").wait("password stays as it was").press("y").wait("n Add")
	if u.password("shop") != backupSecret || !u.job("shop").Enabled {
		t.Errorf("the password was changed; %+v", u.job("shop"))
	}
	u.press("enter").wait("not even you").press("enter").wait("Backup password of job shop")
	shown := regexp.MustCompile(`(?m)^\s+(\w+(-\w+)+)\s*$`).FindStringSubmatch(u.screen())
	if shown == nil {
		t.Fatalf("no password on\n%s", u.screen())
	}
	u.paste(shown[1]).press("enter").wait("n Add")
	if _, s := u.w.Settings(); !reflect.DeepEqual(s.Passwords["shop"], []string{shown[1], backupSecret}) || !u.job("shop").Enabled {
		t.Errorf("got %v", s.Passwords)
	}
}

func TestNewJobWithoutCron(t *testing.T) {
	u := shopUI(t)
	u.w.Run.Lack("crontab")
	toSecret(toEncryption(toDatabases(u, "blog"))).wait("Backup password").paste(u.password("blog")).press("enter")
	u.wait("Job blog is saved and enabled", "! ", "crontab")
	if !u.job("blog").Enabled {
		t.Error("the job is not enabled")
	}
}

func TestPlanRoundTrip(t *testing.T) {
	for cron, want := range map[string]plan{
		"30 2 * * *":   {Kind: "daily", Hour: 2, Minute: 30},
		"0 3 * * 0":    {Kind: "weekly", Hour: 3},
		"0 4 1 * *":    {Kind: "monthly", Hour: 4, Day: 1},
		"0 */6 * * *":  {Kind: "hours", Every: 6},
		"0 * * * *":    {Kind: "hours", Every: 1},
		"":             {Kind: "none"},
		"5 4 1,15 * *": {Kind: "custom", Custom: "5 4 1,15 * *"},
		"0 */5 * * *":  {Kind: "custom", Custom: "0 */5 * * *"},
		"0 4 31 * *":   {Kind: "custom", Custom: "0 4 31 * *"},
		"0 25 * * *":   {Kind: "custom", Custom: "0 25 * * *"},
		"@daily":       {Kind: "custom", Custom: "@daily"},
		"05 04 * * *":  {Kind: "daily", Hour: 4, Minute: 5},
	} {
		got := readPlan(cron)
		if got != want {
			t.Errorf("%q: got %+v, want %+v", cron, got, want)
		}
		if again := readPlan(got.Cron()); again != got {
			t.Errorf("%q became %q", cron, got.Cron())
		}
	}
	if got := readPlan("0 3 * * 7"); got != (plan{Kind: "weekly", Hour: 3}) {
		t.Errorf("got %+v", got)
	}
}

// elsewhere changes the job as another session would.
func elsewhere(t *testing.T, w *testkit.World, f func(*config.Job)) config.Job {
	t.Helper()
	c, _ := w.Settings()
	j := c.Jobs["shop"]
	j.Sources = slices.Clone(j.Sources)
	f(&j)
	must(t, newManager(t, w).SaveJob(context.Background(), "shop", manage.JobChange{Job: j}, false))
	c, _ = w.Settings()
	return c.Jobs["shop"]
}

func TestStaleFormSavesNothing(t *testing.T) {
	more := func(j *config.Job) { j.Retention.Daily, j.Enabled = 90, false }
	for name, first := range map[string]func(*env) screen{
		"part":     func(e *env) screen { return newJobPart(e, "shop", "notify") },
		"password": func(e *env) screen { return renew(e, "shop", "password", false) },
	} {
		t.Run(name, func(t *testing.T) {
			w := testkit.New(t)
			setUp(t, w)
			u := newUI(t, w, first)
			if name == "part" {
				u.wait("When do you want")
			} else {
				u.wait("Type or paste it back")
			}
			want := elsewhere(t, w, more)
			_, secrets := w.Settings()
			if name == "part" {
				u.press("down", "enter")
			} else {
				u.paste(regexp.MustCompile(`\w{6}(-\w{6}){3}`).FindString(u.screen())).press("enter")
			}
			u.wait("was changed in another session")
			if _, after := w.Settings(); !reflect.DeepEqual(u.job("shop"), want) || !reflect.DeepEqual(after, secrets) {
				t.Errorf("got %+v, want %+v", u.job("shop"), want)
			}
		})
	}
}

func TestSourceRemovedElsewhere(t *testing.T) {
	w := testkit.New(t)
	setUp(t, w)
	u := newUI(t, w, func(e *env) screen { return newJobParts(e, "shop") }).wait("Destination")
	elsewhere(t, w, func(j *config.Job) { j.Sources = j.Sources[1:] })
	u.press("enter").wait("was changed in another session")
}
