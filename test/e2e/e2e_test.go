//go:build integration

// Package e2e drives the built snapback binary against real databases and storage.
package e2e

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/DevWizardHQ/snapback/internal/crypt"
)

const backupPassword = "e2e-backup-Pa55 word"

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "snapback-e2e-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "snapback")
	if out, err := exec.Command("go", "build", "-o", binary, "../../cmd/snapback").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, file, text string, mode os.FileMode) string {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(file), 0o755))
	must(t, os.WriteFile(file, []byte(text), mode))
	return file
}

type server struct {
	kind, host, port, user, password string
}

func servers(t *testing.T) []server {
	t.Helper()
	var out []server
	for _, env := range []string{"SNAPBACK_TEST_MYSQL", "SNAPBACK_TEST_MARIADB", "SNAPBACK_TEST_POSTGRES"} {
		raw := os.Getenv(env)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		must(t, err)
		pw, _ := u.User.Password()
		out = append(out, server{u.Scheme, u.Hostname(), u.Port(), u.User.Username(), pw})
	}
	if len(out) == 0 {
		t.Skip("no SNAPBACK_TEST_ database is set")
	}
	return out
}

// eachServer runs the test once for each database server, in parallel.
func eachServer(t *testing.T, f func(t *testing.T, s server)) {
	for _, s := range servers(t) {
		t.Run(s.kind, func(t *testing.T) {
			t.Parallel()
			f(t, s)
		})
	}
}

func (s server) postgres() bool { return s.kind == "postgresql" }

func (s server) sql(t *testing.T, db, query string) string {
	t.Helper()
	var c *exec.Cmd
	if s.postgres() {
		if db == "" {
			db = "postgres"
		}
		c = exec.Command("psql", "-h", s.host, "-p", s.port, "-U", s.user, "-d", db, "-XAtq", "-v", "ON_ERROR_STOP=1", "-c", query)
		c.Env = append(os.Environ(), "PGPASSWORD="+s.password)
	} else {
		client := "mysql"
		if _, err := exec.LookPath("mariadb"); err == nil && s.kind == "mariadb" {
			client = "mariadb"
		}
		c = exec.Command(client, "--no-defaults", "-h", s.host, "-P", s.port, "-u", s.user, "-N", "-B", "-e", query, db)
		c.Env = append(os.Environ(), "MYSQL_PWD="+s.password)
	}
	var errOut bytes.Buffer
	c.Stderr = &errOut
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%s: %v: %s", query, err, errOut.String())
	}
	return strings.TrimSpace(string(out))
}

func random(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	_, err := rand.Read(b)
	must(t, err)
	return hex.EncodeToString(b)
}

// database makes a filled database; it and every name made from it are dropped at the end.
func (s server) database(t *testing.T) string {
	t.Helper()
	name := "sb_e2e_" + random(t)
	quote := "`"
	if s.postgres() {
		quote = `"`
	}
	t.Cleanup(func() {
		for _, suffix := range []string{"", "_copy", "_v1"} {
			s.sql(t, "", "DROP DATABASE IF EXISTS "+quote+name+suffix+quote)
		}
	})
	s.sql(t, "", "CREATE DATABASE "+quote+name+quote)
	s.sql(t, name, "CREATE TABLE items (id INT PRIMARY KEY, title VARCHAR(80) NOT NULL)")
	s.sql(t, name, "INSERT INTO items VALUES (1, 'plain'), (2, 'it''s \"quoted\"'), (3, 'বাংলা')")
	return name
}

func (s server) noTestLeft(t *testing.T) {
	t.Helper()
	query := "SELECT schema_name FROM information_schema.schemata"
	if s.postgres() {
		query = "SELECT datname FROM pg_database"
	}
	if all := s.sql(t, "", query); strings.Contains(all, "snapback_test_") {
		t.Errorf("left behind: %s", all)
	}
}

func (s server) rows(t *testing.T, db string) string {
	t.Helper()
	return s.sql(t, db, "SELECT id, title FROM items ORDER BY id")
}

type machine struct {
	t       *testing.T
	home    string
	bin     string
	storage string
	bucket  string
	secrets []string
	output  strings.Builder
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	m := &machine{t: t, storage: t.TempDir(), bucket: "snapback-e2e-" + random(t)}
	m.freshHome()
	if raw := os.Getenv("SNAPBACK_TEST_S3"); raw != "" {
		u, err := url.Parse(raw)
		must(t, err)
		pw, _ := u.User.Password()
		m.rclone("mkdir", fmt.Sprintf(":s3,provider=Minio,access_key_id=%s,secret_access_key=%s,endpoint='http://%s':%s", u.User.Username(), pw, u.Host, m.bucket))
	}
	return m
}

func (m *machine) freshHome() {
	m.t.Helper()
	m.home, m.bin = m.t.TempDir(), m.t.TempDir()
	write(m.t, filepath.Join(m.home, ".config/rclone/rclone.conf"), "[e2e]\ntype = alias\nremote = "+m.storage+"\n", 0o600)
	write(m.t, filepath.Join(m.bin, "crontab"), `#!/bin/sh
if [ "$1" = -l ]; then cat "$HOME/crontab.txt" 2>/dev/null; exit 0; fi
cat > "$HOME/crontab.txt"
`, 0o755)
}

func (m *machine) env() []string {
	return append(os.Environ(), "HOME="+m.home, "PATH="+m.bin+":"+os.Getenv("PATH"), "XDG_CONFIG_HOME=")
}

func (m *machine) rclone(args ...string) string {
	m.t.Helper()
	c := exec.Command("rclone", args...)
	c.Env = m.env()
	out, err := c.CombinedOutput()
	if err != nil {
		m.t.Fatalf("rclone: %v: %s", err, out)
	}
	return string(out)
}

func (m *machine) secret(text string) string {
	m.t.Helper()
	m.secrets = append(m.secrets, text)
	return write(m.t, filepath.Join(m.t.TempDir(), "secret"), text+"\n", 0o600)
}

func (m *machine) command(args ...string) *exec.Cmd {
	c := exec.Command(binary, args...)
	c.Env, c.Dir = m.env(), m.home
	return c
}

func (m *machine) run(args ...string) (int, string) {
	m.t.Helper()
	c := m.command(args...)
	out, err := c.CombinedOutput()
	m.output.Write(out)
	if c.ProcessState == nil {
		m.t.Fatal(err)
	}
	return c.ProcessState.ExitCode(), string(out)
}

func (m *machine) ok(args ...string) string {
	m.t.Helper()
	code, out := m.run(args...)
	if code != 0 {
		m.t.Fatalf("snapback %s: exit %d\n%s", strings.Join(args, " "), code, out)
	}
	return out
}

func (m *machine) addDestination() {
	m.t.Helper()
	raw := os.Getenv("SNAPBACK_TEST_S3")
	if raw == "" {
		m.ok("destination", "add", "main", "--remote", "e2e", "--bucket", m.bucket, "--path", "backups")
		return
	}
	u, err := url.Parse(raw)
	must(m.t, err)
	pw, _ := u.User.Password()
	m.ok("destination", "add", "main", "--provider", "Minio", "--endpoint", "http://"+u.Host, "--access-key-id", u.User.Username(),
		"--secret-key-file", m.secret(pw), "--bucket", m.bucket, "--path", "backups")
}

func (m *machine) addJob(s server, db, files string, extra ...string) {
	m.t.Helper()
	m.ok("server", "init", "e2e")
	m.addDestination()
	m.ok(append([]string{"job", "add", "shop", "--type", s.kind, "--host", s.host, "--port", s.port, "--user", s.user,
		"--password-file", m.secret(s.password), "--database", db, "--path", files}, extra...)...)
}

func (m *machine) files() string {
	m.t.Helper()
	dir := m.t.TempDir()
	write(m.t, filepath.Join(dir, "a.txt"), "hello", 0o640)
	write(m.t, filepath.Join(dir, "sub/ফাইল name.txt"), "inner", 0o600)
	must(m.t, os.Symlink("a.txt", filepath.Join(dir, "link")))
	return dir
}

func (m *machine) sameFiles(want, got string) {
	m.t.Helper()
	if out, err := exec.Command("diff", "-r", want, got).CombinedOutput(); err != nil {
		m.t.Errorf("files differ: %s", out)
	}
	if to, err := os.Readlink(filepath.Join(got, "link")); err != nil || to != "a.txt" {
		m.t.Errorf("link: %q, %v", to, err)
	}
}

func (m *machine) backups(args ...string) (ids []string) {
	m.t.Helper()
	c := m.command(append([]string{"list", "--json"}, args...)...)
	out, err := c.Output()
	must(m.t, err)
	var jobs []struct {
		Server  string
		Backups []struct{ ID, Result string }
	}
	must(m.t, json.Unmarshal(out, &jobs))
	for _, j := range jobs {
		for _, b := range j.Backups {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

func keyPair(t *testing.T) (private, public string) {
	t.Helper()
	private, public, err := crypt.GenerateKey()
	must(t, err)
	return private, public
}

func TestFullCycle(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		for _, mode := range []string{"password", "key"} {
			t.Run(mode, func(t *testing.T) {
				m := newMachine(t)
				db, files := s.database(t), m.files()
				want := s.rows(t, db)
				var unlock []string
				if mode == "password" {
					m.addJob(s, db, files, "--backup-password-file", m.secret(backupPassword))
				} else {
					private, public := keyPair(t)
					m.addJob(s, db, files, "--public-key", public, "--test-schedule", "0 0 * * *")
					settings := filepath.Join(m.home, ".snapback", "config.toml")
					b, err := os.ReadFile(settings)
					must(t, err)
					must(t, os.WriteFile(settings, regexp.MustCompile(`since = \S+`).ReplaceAll(b, []byte("since = 2020-01-01T00:00:00Z")), 0o600))
					unlock = []string{"--key-file", m.secret(private)}
				}
				m.ok("test")
				m.ok("backup")
				id := m.backups()[0]
				m.ok("verify", "shop", id)
				if _, text := m.run("doctor"); mode == "key" && !strings.Contains(text, "was good") {
					t.Errorf("the backup was not tried: %s", text)
				}
				m.ok(append([]string{"restore-test", "shop"}, unlock...)...)
				s.noTestLeft(t)
				restore := append([]string{"restore", "shop", "--yes"}, unlock...)
				out := filepath.Join(m.home, "out")
				m.ok(append(restore, "--db", db+":"+db+"_copy", "--files", files, "--to", out)...)
				if got := s.rows(t, db+"_copy"); got != want {
					t.Errorf("got %q, want %q", got, want)
				}
				m.sameFiles(files, filepath.Join(out, files))
				s.sql(t, db, "DELETE FROM items WHERE id = 1")
				if code, text := m.run(append(restore, "--db", db)...); code != 1 || !strings.Contains(text, "--overwrite") {
					t.Errorf("exit %d: %s", code, text)
				}
				m.ok(append(restore, "--db", db, "--overwrite")...)
				if got := s.rows(t, db); got != want {
					t.Errorf("got %q, want %q", got, want)
				}
				must(t, os.Remove(filepath.Join(files, "a.txt")))
				m.ok(append(restore, "--files", filepath.Join(files, "a.txt"), "--in-place")...)
				if b, _ := os.ReadFile(filepath.Join(files, "a.txt")); string(b) != "hello" {
					t.Errorf("got %q", b)
				}
			})
		}
	})
}

func TestLostServer(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		m := newMachine(t)
		db := s.database(t)
		want := s.rows(t, db)
		m.addJob(s, db, m.files(), "--backup-password-file", m.secret(backupPassword))
		m.ok("backup")
		m.freshHome()
		m.addDestination()
		var name string
		for _, line := range strings.Split(m.ok("list", "--all-servers"), "\n") {
			if before, _, ok := strings.Cut(line, " / shop"); ok {
				name = before
			}
		}
		if !strings.HasPrefix(name, "e2e-") {
			t.Fatalf("server not found: %q", name)
		}
		m.ok("restore", "shop", "--server", name, "--password-file", m.secret(backupPassword), "--db", db+":"+db+"_copy",
			"--db-type", s.kind, "--db-host", s.host, "--db-port", s.port, "--db-user", s.user, "--db-password-file", m.secret(s.password), "--yes")
		if got := s.rows(t, db+"_copy"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func TestOpensWithAgeTool(t *testing.T) {
	s := servers(t)[0]
	m := newMachine(t)
	private, public := keyPair(t)
	m.addJob(s, s.database(t), m.files(), "--public-key", public)
	m.ok("backup")
	id := m.backups()[0]
	m.ok("download", "shop", id, m.home)
	c := exec.Command("bash", "-o", "pipefail", "-c", `age -d -i "$1" "$2" | zstd -d | tar -t`, "bash", m.secret(private), filepath.Join(m.home, id+".tar.zst.age"))
	out, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "databases/") || !strings.Contains(string(out), "files/") {
		t.Errorf("%v: %s", err, out)
	}
}

func TestPruneOnRealStorage(t *testing.T) {
	m := newMachine(t)
	m.ok("server", "init", "e2e")
	m.addDestination()
	m.ok("job", "add", "shop", "--path", m.files(), "--backup-password-file", m.secret(backupPassword),
		"--last", "4", "--daily", "0", "--weekly", "0", "--monthly", "0", "--yearly", "0")
	var all []string // oldest first; names made in one second do not sort by age
	for range 4 {
		m.ok("backup")
		for _, id := range m.backups() {
			if !slices.Contains(all, id) {
				all = append(all, id)
			}
		}
	}
	if len(all) != 4 {
		t.Fatalf("got %v", all)
	}
	m.ok("pin", "shop", all[0])
	m.ok("job", "edit", "shop", "--last", "1")
	m.ok("prune", "shop", "--dry-run")
	if got := m.backups(); len(got) != 4 {
		t.Fatalf("a dry run deleted: %v", got)
	}
	m.ok("prune", "shop", "--yes")
	got, want := m.backups(), []string{all[0], all[3]}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got %v from %v", got, all)
	}
	m.ok("verify", "shop", all[3])
}

func TestV1Upgrade(t *testing.T) {
	for _, tool := range []string{"zip", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	eachServer(t, func(t *testing.T, s server) {
		m := newMachine(t)
		if runtime.GOOS != "linux" {
			write(t, filepath.Join(m.bin, "flock"), "#!/bin/sh\n", 0o755)
		}
		db, files := s.database(t), m.files()
		want := s.rows(t, db)
		v1 := func(name string, args ...string) {
			c := exec.Command(name, args...)
			c.Env = m.env()
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("v1 %v: %v\n%s", args, err, out)
			}
		}
		installer, err := filepath.Abs("../install/testdata/v1-install.sh")
		must(t, err)
		v1("bash", installer)
		must(t, os.MkdirAll(filepath.Join(m.storage, m.bucket, "old"), 0o755))
		config := filepath.Join(m.home, ".snapback/config.conf")
		driver := "mysql"
		if s.postgres() {
			driver = "postgresql"
		}
		write(t, config, fmt.Sprintf(`RCLONE_REMOTE="e2e"
S3_BUCKET="%s"
S3_PATH_PREFIX="old"
DB_DRIVER="%s"
DB_HOST="%s"
DB_PORT="%s"
DB_NAME="%s"
DB_USER="%s"
DB_PASSWORD='%s'
DB_MULTIPLE=""
BACKUP_PREFIX="backup"
BACKUP_DATABASE=true
BACKUP_FILES=true
ZIP_PASSWORD='%s'
VERIFY_UPLOAD=false
WEBHOOK_URL=""
FILES_INCLUDE=("%s")
FILES_EXCLUDE=()
KEEP_ALL_BACKUPS_FOR_DAYS=7
KEEP_DAILY_BACKUPS_FOR_DAYS=16
KEEP_WEEKLY_BACKUPS_FOR_WEEKS=8
KEEP_MONTHLY_BACKUPS_FOR_MONTHS=4
KEEP_YEARLY_BACKUPS_FOR_YEARS=2
DELETE_OLDEST_WHEN_EXCEEDS_MB=5000
`, m.bucket, driver, s.host, s.port, db, s.user, s.password, backupPassword, files), 0o644)
		old := filepath.Join(m.home, "bin/snapback")
		v1(old, "backup")
		v1(old, "cron", "0 4 * * *")

		m.ok("import-v1", "--activate")
		cron, err := os.ReadFile(filepath.Join(m.home, "crontab.txt"))
		must(t, err)
		if !strings.Contains(string(cron), "0 4 * * *") || strings.Contains(string(cron), old) {
			t.Errorf("crontab: %s", cron)
		}
		m.ok("backup")
		var zipped string
		for _, word := range strings.Fields(m.ok("list")) {
			if strings.HasSuffix(word, ".zip") {
				zipped = word
			}
		}
		m.ok("restore", "main", "--backup", zipped, "--db", db+":"+db+"_v1", "--yes")
		m.ok("restore", "main", "--db", db+":"+db+"_copy", "--yes")
		for _, name := range []string{db + "_v1", db + "_copy"} {
			if got := s.rows(t, name); got != want {
				t.Errorf("%s: got %q, want %q", name, got, want)
			}
		}
	})
}

func TestNoSecretLeaks(t *testing.T) {
	s := servers(t)[0]
	m := newMachine(t)
	db := s.database(t)
	private, public := keyPair(t)
	m.addJob(s, db, m.files(), "--public-key", public)

	stop := watchCommands()
	m.ok("backup")
	m.ok("restore", "shop", "--key-file", m.secret(private), "--db", db+":"+db+"_copy", "--yes")
	m.ok("config", "show")
	m.run("restore", "shop", "--key-file", m.secret("AGE-SECRET-KEY-WRONG"), "--db", db, "--yes")
	commands := stop()
	if !strings.Contains(commands, binary) {
		t.Fatal("the process list never showed snapback")
	}

	places := m.places()
	places["command lines"], places["output"] = commands, m.output.String()
	m.noSecretIn(places)
}

// watchCommands records every command line on the machine until the returned function is called.
func watchCommands() func() string {
	stop, seen := make(chan struct{}), make(chan string, 1)
	go func() {
		var all strings.Builder
		for {
			select {
			case <-stop:
				seen <- all.String()
				return
			default:
				out, _ := exec.Command("ps", "axww", "-o", "args").Output()
				all.Write(out)
			}
		}
	}()
	return func() string { close(stop); return <-seen }
}

// places are the files of Snapback and the storage, apart from the one for secrets.
func (m *machine) places() map[string]string {
	m.t.Helper()
	places := map[string]string{}
	for _, root := range []string{filepath.Join(m.home, ".snapback"), m.storage} {
		must(m.t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Base(p) == "secrets.toml" {
				return err
			}
			b, err := os.ReadFile(p)
			places[p] = string(b)
			return err
		}))
	}
	return places
}

func (m *machine) noSecretIn(places map[string]string) {
	m.t.Helper()
	for _, secret := range m.secrets {
		for place, text := range places {
			if strings.Contains(text, secret) {
				m.t.Errorf("a secret is in %s", place)
			}
		}
	}
	st, err := os.Stat(filepath.Join(m.home, ".snapback/secrets.toml"))
	must(m.t, err)
	if st.Mode().Perm() != 0o600 {
		m.t.Errorf("secrets file mode %v", st.Mode())
	}
}

func TestKillDuringBackup(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		m := newMachine(t)
		db := s.database(t)
		m.addJob(s, db, m.files(), "--backup-password-file", m.secret(backupPassword))
		started := filepath.Join(m.home, "started")
		names := []string{"mysqldump", "mariadb-dump"}
		if s.postgres() {
			names = []string{"pg_dump"}
		}
		for _, name := range names {
			write(t, filepath.Join(m.bin, name), "#!/bin/sh\necho partial\n: > '"+started+"'\nsleep 5\n", 0o755)
		}
		c := m.command("backup")
		must(t, c.Start())
		for range 200 {
			if _, err := os.Stat(started); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, err := os.Stat(started); err != nil {
			t.Fatal("the dump never started")
		}
		must(t, c.Process.Signal(syscall.SIGKILL))
		_ = c.Wait()
		for _, name := range names {
			must(t, os.Remove(filepath.Join(m.bin, name)))
		}
		if got := m.backups(); len(got) != 0 {
			t.Errorf("a killed backup is listed: %v", got)
		}
		m.ok("backup")
		if got := m.backups(); len(got) != 1 {
			t.Errorf("got %v", got)
		}
		left, err := os.ReadDir(filepath.Join(m.home, ".snapback/state/work"))
		must(t, err)
		if len(left) != 0 {
			t.Errorf("left behind: %v", left)
		}
	})
}

func peakMB(c *exec.Cmd) int64 {
	kb := c.ProcessState.SysUsage().(*syscall.Rusage).Maxrss
	if runtime.GOOS == "darwin" {
		kb /= 1024
	}
	return int64(kb) / 1024
}

// The limit covers rclone too, whose memory counts as Snapback's here.
func TestMemoryStaysLow(t *testing.T) {
	const fileMB, limitMB = 400, 120
	m := newMachine(t)
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "big"))
	must(t, err)
	_, err = io.CopyN(f, rand.Reader, fileMB<<20)
	must(t, err)
	must(t, f.Close())
	m.ok("server", "init", "e2e")
	m.addDestination()
	password, err := crypt.GeneratePassword()
	must(t, err)
	m.ok("job", "add", "shop", "--path", dir, "--backup-password-file", m.secret(password))
	for _, args := range [][]string{{"backup"}, {"restore", "--files", "/", "--to", t.TempDir(), "--yes"}} {
		c := m.command(args...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		peak := peakMB(c)
		t.Logf("%s used %d MB", args[0], peak)
		if peak > limitMB {
			t.Errorf("%s used %d MB, more than %d", args[0], peak, limitMB)
		}
	}
}
