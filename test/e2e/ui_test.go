//go:build integration

package e2e

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

const (
	enter = "\r"
	esc   = "\x1b"
	down  = "\x1b[B"
	clear = "\x15"
)

// terminal runs the UI as a person sees it.
type terminal struct {
	t      *testing.T
	c      *exec.Cmd
	f      *os.File
	screen *cvt.SafeEmulator
	mu     sync.Mutex
	raw    bytes.Buffer
	end    chan struct{}
}

func (m *machine) ui() *terminal {
	m.t.Helper()
	c := m.command()
	c.Env = append(c.Env, "TERM=xterm-256color", "COLORTERM=truecolor", "NO_COLOR=")
	f, err := pty.StartWithSize(c, &pty.Winsize{Rows: 40, Cols: 100})
	must(m.t, err)
	u := &terminal{t: m.t, c: c, f: f, screen: cvt.NewSafeEmulator(100, 40), end: make(chan struct{})}
	go func() { _, _ = io.Copy(f, u.screen) }() // answers to what the program asks its terminal
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := f.Read(b)
			u.mu.Lock()
			u.raw.Write(b[:n])
			u.mu.Unlock()
			_, _ = u.screen.Write(b[:n])
			if err != nil {
				break
			}
		}
		_ = c.Wait()
		close(u.end)
	}()
	m.t.Cleanup(func() {
		_ = c.Process.Kill()
		<-u.end
		_ = f.Close()
		_ = u.screen.Close()
	})
	return u
}

func (u *terminal) output() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.raw.String()
}

func (u *terminal) text() string { return ansi.Strip(u.screen.Render()) }

func (u *terminal) wait(texts ...string) *terminal {
	u.t.Helper()
	for _, text := range texts {
		for end := time.Now().Add(30 * time.Second); !strings.Contains(strings.Join(strings.Fields(u.text()), " "), text); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				u.t.Fatalf("never saw %q; the screen is:\n%s", text, u.text())
			}
		}
	}
	return u
}

// keys sends each key on its own, as a person does.
func (u *terminal) keys(keys ...string) *terminal {
	u.t.Helper()
	for _, k := range keys {
		_, err := u.f.WriteString(k)
		must(u.t, err)
		time.Sleep(80 * time.Millisecond)
	}
	return u
}

func (u *terminal) quit() {
	u.t.Helper()
	u.keys("q")
	u.ends(5 * time.Second)
	if code := u.c.ProcessState.ExitCode(); code != 0 {
		u.t.Errorf("exit %d", code)
	}
}

func (u *terminal) ends(within time.Duration) {
	u.t.Helper()
	select {
	case <-u.end:
	case <-time.After(within):
		u.t.Fatalf("still running; the screen is:\n%s", u.text())
	}
}

// hangUp closes the terminal, as a lost SSH connection does.
func (u *terminal) hangUp() {
	u.t.Helper()
	must(u.t, u.f.Close())
	done := make(chan struct{})
	go func() { <-u.end; close(done) }()
	select {
	case <-done:
	case <-time.After(35 * time.Second):
		u.t.Fatal("still running after the terminal was closed")
	}
}

func (m *machine) workIsEmpty() {
	m.t.Helper()
	left, err := os.ReadDir(filepath.Join(m.home, ".snapback/state/work"))
	must(m.t, err)
	if len(left) != 0 {
		m.t.Errorf("left behind: %v", left)
	}
}

func appears(t *testing.T, file string) {
	t.Helper()
	for range 400 {
		if _, err := os.Stat(file); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal(file + " never appeared")
}

// setUp goes from an empty server to the first backup, and returns the backup password.
func (m *machine) setUp(u *terminal, s server, db string) string {
	m.t.Helper()
	u.wait("Set up this server").keys(enter).wait("Name of this server").keys(clear, "e2e", enter)
	u.wait("for you, such as main").keys("main", enter).wait("Where are the backups stored?").keys(down, enter)
	u.wait("its name in rclone").keys("e2e", enter, m.bucket, enter, "backups", enter)
	u.wait("for the job, such as shop").keys("shop", enter).wait("What should be backed up?").keys(enter)
	u.wait("What kind of database server?")
	for _, kind := range []string{"mysql", "mariadb", "postgresql"} {
		if kind == s.kind {
			break
		}
		u.keys(down)
	}
	u.keys(enter).wait("Host").keys(clear, s.host, enter, s.port, enter, s.user, enter, s.password, enter)
	u.wait("Which databases?").keys(enter).wait("Databases", db).keys("/", db, enter, " ", enter)
	u.wait("Where to?").keys(enter).wait("How often?").keys(enter).wait("Time").keys(enter).wait("How are the backups locked?").keys(enter)
	u.wait("Newest").keys(enter, enter, enter, enter, enter).wait("Size limit").keys(enter, enter)
	u.wait("Save this job?").keys(enter).wait("Backup password of job shop")
	b, err := os.ReadFile(filepath.Join(m.home, ".snapback/secrets.toml"))
	must(m.t, err)
	_, rest, _ := strings.Cut(string(b), "[passwords]")
	_, rest, _ = strings.Cut(rest, "['")
	password, _, ok := strings.Cut(rest, "'")
	if !ok || !strings.Contains(u.text(), password) {
		m.t.Fatalf("the screen does not show the saved password:\n%s", u.text())
	}
	m.secrets = append(m.secrets, password)
	u.keys("\x1b[200~"+password+"\x1b[201~", enter).wait("Job shop is saved and enabled", "b Run the first backup")
	return password
}

func TestUIFirstBackup(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, s server) {
		m := newMachine(t)
		db := s.database(t)
		want := s.rows(t, db)
		u := m.ui()
		m.setUp(u, s, db)
		u.keys("b").wait("✓ complete backup shop_").keys(enter).wait("KEPT", "1 enabled")
		u.keys("r").wait("Which backup?", "✓ complete").keys(enter).wait("What should be restored?").keys(enter).wait("How?").keys(enter)
		u.wait(db+"_restored").keys(clear, db+"_copy", enter).wait("Start the restore?").keys(enter).wait("is restored as " + db + "_copy")
		if got := s.rows(t, db+"_copy"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		u.keys(enter, esc).wait("KEPT").quit()
	})
}

func TestUIHangup(t *testing.T) {
	t.Parallel()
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
			write(t, filepath.Join(m.bin, name), "#!/bin/sh\necho partial\n: > '"+started+"'\nsleep 60\n", 0o755)
		}
		u := m.ui().wait("KEPT", "shop").keys("b")
		appears(t, started)
		u.hangUp()
		m.workIsEmpty()
		for _, name := range names {
			must(t, os.Remove(filepath.Join(m.bin, name)))
		}
		if got := m.backups(); len(got) != 0 {
			t.Errorf("a broken backup is listed: %v", got)
		}
		m.ui().wait("✗ failed").keys("b").wait("✓ complete backup shop_").keys(enter).wait("KEPT").quit()
	})
}

func TestUIHangupDuringReplace(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, s server) {
		m := newMachine(t)
		db := s.database(t)
		m.addJob(s, db, m.files(), "--backup-password-file", m.secret(backupPassword))
		m.ok("backup")
		s.sql(t, db, "DELETE FROM items WHERE id = 1")
		want := s.rows(t, db)
		started := filepath.Join(m.home, "started")
		names := []string{"mysql", "mariadb"}
		if s.postgres() {
			names = []string{"psql"}
		}
		for _, name := range names {
			real, err := exec.LookPath(name)
			if err != nil {
				continue
			}
			// The first load of a dump stops halfway; everything else goes through.
			script := `#!/bin/sh
case " $* " in *" --binary-mode "*) if [ ! -e 'STARTED' ]; then : > 'STARTED'; sleep 60; fi ;; esac
exec 'REAL' "$@"
`
			if s.postgres() {
				script = `#!/bin/sh
IFS= read -r first
case "$first" in --*) if [ ! -e 'STARTED' ]; then : > 'STARTED'; sleep 60; fi ;; esac
{ printf '%s\n' "$first"; cat; } | 'REAL' "$@"
`
			}
			write(t, filepath.Join(m.bin, name), strings.NewReplacer("STARTED", started, "REAL", real).Replace(script), 0o755)
		}
		u := m.ui().wait("KEPT", "shop").keys("r").wait("Which backup?", "✓ complete").keys(enter).wait("What should be restored?").keys(enter)
		u.wait("How?").keys(down, enter).wait("will be replaced").keys(db, enter).wait("Start the restore?").keys(enter)
		appears(t, started)
		u.hangUp()
		if got := s.rows(t, db); got != want {
			t.Errorf("got %q, want the data from before, %q", got, want)
		}
		m.workIsEmpty()
	})
}

func TestUINoSecretLeaks(t *testing.T) {
	t.Parallel()
	s := servers(t)[0]
	m := newMachine(t)
	m.secret(s.password)
	db := s.database(t)
	commands := watchCommands()
	u := m.ui()
	password := m.setUp(u, s, db)
	shown := len(u.output())
	u.keys("b").wait("✓ complete backup shop_").keys(enter).wait("KEPT").keys("r").wait("Which backup?", "✓ complete").keys(enter)
	u.wait("What should be restored?").keys(enter).wait("How?").keys(enter).wait("_restored").keys(clear, db+"_copy", enter)
	u.wait("Start the restore?").keys(enter).wait("is restored as").keys(enter, esc).wait("KEPT").keys("l").wait("shop").keys(esc).wait("KEPT").quit()
	places := m.places()
	places["command lines"] = commands()
	if !strings.Contains(places["command lines"], "rclone") {
		t.Fatal("the process list never showed rclone")
	}
	places["terminal after the password was confirmed"] = u.output()[shown:]
	m.noSecretIn(places)
	if strings.Contains(u.output(), s.password) {
		t.Error("the terminal showed the database password")
	}
	if ansi.Strip(u.output()) == "" || password == "" {
		t.Fatal("nothing was seen")
	}
}

func TestUIMemory(t *testing.T) {
	t.Parallel()
	const fileMB, idleMB, limitMB = 400, 40, 120
	m := newMachine(t)
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "big"))
	must(t, err)
	_, err = io.CopyN(f, rand.Reader, fileMB<<20)
	must(t, err)
	must(t, f.Close())
	m.ok("server", "init", "e2e")
	m.addDestination()
	m.ok("job", "add", "shop", "--path", dir, "--backup-password-file", m.secret("abcdef-ghjkmn-pqrstu-vwxyz2"))
	u := m.ui().wait("KEPT", "shop")
	time.Sleep(10 * time.Second)
	out, err := exec.Command("ps", "-o", "rss=", "-p", fmt.Sprint(u.c.Process.Pid)).Output()
	must(t, err)
	var kb int
	_, err = fmt.Sscan(string(out), &kb)
	must(t, err)
	t.Logf("idle: %d MB", kb/1024)
	if kb/1024 > idleMB {
		t.Errorf("idle: %d MB, more than %d", kb/1024, idleMB)
	}
	u.keys("b").wait("✓ complete backup shop_").keys(enter).wait("KEPT").quit()
	peak := peakMB(u.c)
	t.Logf("backup: %d MB", peak)
	if peak > limitMB {
		t.Errorf("backup used %d MB, more than %d", peak, limitMB)
	}
}

func TestUIInstallsMissingTool(t *testing.T) {
	m := &machine{t: t, storage: t.TempDir()}
	m.freshHome()
	rclone := filepath.Join(m.bin, "rclone")
	write(t, rclone, "#!/bin/sh\necho rclone v1.50.0\n", 0o755)
	write(t, filepath.Join(m.bin, "sudo"), "#!/bin/sh\nexec \"$@\"\n", 0o755)
	write(t, filepath.Join(m.bin, "unzip"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(m.bin, "curl"), "#!/bin/sh\necho 'echo no space left; exit 3'\n", 0o755)
	u := m.ui().wait("rclone 1.50.0 is too old", "curl -fsSL https://rclone.org/install.sh | sudo bash")
	u.keys("i").wait("Run this command now?").keys("y").wait("no space left", "Press enter to go back").keys(enter)
	u.wait("The installation did not work", "What is this server?")
	write(t, filepath.Join(m.bin, "curl"), "#!/bin/sh\necho \"echo '#!/bin/sh' > '"+rclone+"'; echo 'echo rclone v1.99.0' >> '"+rclone+"'\"\n", 0o755)
	u.keys("i").wait("Run this command now?").keys("y")
	for end := time.Now().Add(20 * time.Second); strings.Contains(u.text(), "too old") || !strings.Contains(u.text(), "What is this server?"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the screen is:\n%s", u.text())
		}
	}
	u.keys(down, enter).wait("such as main or offsite")
	_ = u.c.Process.Kill()
}
