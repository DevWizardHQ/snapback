package ui

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/engine"
	"github.com/DevWizardHQ/snapback/internal/manage"
	"github.com/DevWizardHQ/snapback/internal/testkit"
)

var must = testkit.Must

// backupSecret looks like a generated password, which is cheap to use.
const backupSecret = "abcdef-ghjkmn-pqrstu-vwxyz2"

// uiTest drives the real program without a terminal, and checks every picture it draws.
type uiTest struct {
	t       *testing.T
	w       *testkit.World
	m       *manage.Manager
	r       *root
	p       *tea.Program
	end     chan error
	mu      sync.Mutex
	picture string
	secrets []string
	shown   map[string]bool // secrets that may be on the screen
	running map[int]time.Time
	next    int
	problem string
}

// answerMsg keeps a command counted until its message was handled.
type answerMsg struct {
	id  int
	msg tea.Msg
}

type syncMsg struct{ seen chan struct{} }

// watched looks at the root model from outside.
type watched struct {
	u *uiTest
	r *root
}

func (w watched) Init() tea.Cmd { return w.u.watch(w.r.Init()) }

func (w watched) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m, ok := msg.(answerMsg); ok {
		defer w.u.finished(m.id)
		msg = m.msg
	}
	if s, ok := msg.(syncMsg); ok {
		w.u.look()
		close(s.seen)
		return w, nil
	}
	_, cmd := w.r.Update(msg)
	w.u.look()
	return w, w.u.watch(cmd)
}

func (w watched) View() tea.View { return w.r.View() }

var (
	colour  = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
	control = regexp.MustCompile(`[\x00-\x09\x0b-\x1f\x7f-\x9f]`)
)

func (u *uiTest) look() {
	content := u.r.View().Content
	plain := colour.ReplaceAllString(content, "")
	u.mu.Lock()
	defer u.mu.Unlock()
	u.picture = plain
	fail := func(what string) {
		if u.problem == "" {
			u.problem = what + ":\n" + plain
		}
	}
	lines := strings.Split(plain, "\n")
	if u.r.width == 80 && len(lines) > 24 {
		fail("higher than the terminal")
	}
	for _, l := range lines {
		if u.r.width == 80 && ansi.StringWidth(l) > 80 {
			fail("wider than the terminal")
		}
	}
	if found := control.FindString(plain); found != "" {
		fail("a control character is on the screen")
	}
	for _, s := range u.secrets {
		if strings.Contains(plain, s) && !u.shown[s] {
			fail("the secret " + s + " is on the screen")
		}
	}
}

func (u *uiTest) finished(id int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.running, id)
}

func (u *uiTest) watch(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	name := runtime.FuncForPC(reflect.ValueOf(cmd).Pointer()).Name()
	if strings.Contains(name, "/cursor.") || strings.Contains(name, ").every.") {
		return cmd
	}
	u.mu.Lock()
	id := u.next
	u.next++
	u.running[id] = time.Now()
	u.mu.Unlock()
	return func() tea.Msg {
		msg := cmd()
		// Batches and sequences are lists of commands.
		if v := reflect.ValueOf(msg); v.IsValid() && v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
			for i := range v.Len() {
				if c := v.Index(i).Interface().(tea.Cmd); c != nil {
					v.Index(i).Set(reflect.ValueOf(u.watch(c)))
				}
			}
			u.finished(id)
			return msg
		}
		if msg == nil || strings.HasSuffix(reflect.TypeOf(msg).PkgPath(), "/bubbletea/v2") {
			u.finished(id)
			return msg
		}
		return answerMsg{id, msg}
	}
}

func (u *uiTest) sync() {
	u.t.Helper()
	s := syncMsg{make(chan struct{})}
	go u.p.Send(s)
	select {
	case <-s.seen:
	case <-time.After(20 * time.Second):
		u.t.Fatalf("the program does not answer; last picture:\n%s", u.screen())
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.problem != "" {
		u.t.Fatal(u.problem)
	}
}

// settle waits for the commands a key started, but not for slow work.
func (u *uiTest) settle() {
	u.t.Helper()
	for {
		u.sync()
		u.mu.Lock()
		young := false
		for _, since := range u.running {
			young = young || time.Since(since) < 40*time.Millisecond
		}
		u.mu.Unlock()
		if !young {
			u.sync()
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// prepare is set by tests that need more of a manager.
var prepare = func(*manage.Manager) {}

func newManager(t *testing.T, w *testkit.World) *manage.Manager {
	t.Helper()
	eng, err := w.Engine()
	must(t, err)
	m, err := manage.New(eng)
	must(t, err)
	m.Binary = "/usr/local/bin/snapback"
	prepare(m)
	return m
}

// newUI starts the program; without first it opens the usual first screen.
func newUI(t *testing.T, w *testkit.World, first ...func(*env) screen) *uiTest {
	t.Helper()
	m := newManager(t, w)
	u := &uiTest{t: t, w: w, m: m, running: map[int]time.Time{}, shown: map[string]bool{}, end: make(chan error, 1),
		secrets: []string{"db-secret", "s3-secret", backupSecret, "admin-secret"}}
	ctx, cancel := context.WithCancel(context.Background())
	u.r = newRoot(ctx, m)
	if len(first) > 0 {
		u.r.stack = []screen{first[0](u.r.env)}
	}
	u.r.overflow = func(what string) {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.problem == "" {
			u.problem = "overflow: " + what
		}
	}
	u.p = tea.NewProgram(watched{u, u.r}, tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(nil), tea.WithOutput(io.Discard),
		tea.WithWindowSize(80, 24), tea.WithoutCatchPanics())
	u.r.quit = u.p.Quit
	go func() {
		_, err := u.p.Run()
		u.end <- err
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-u.end:
		case <-time.After(20 * time.Second):
			t.Error("the program did not end")
		}
		u.r.env.tasks.close()
	})
	u.settle()
	return u
}

func (u *uiTest) screen() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.picture
}

var keyCodes = map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "up": tea.KeyUp, "down": tea.KeyDown,
	"home": tea.KeyHome, "end": tea.KeyEnd, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "backspace": tea.KeyBackspace,
	"left": tea.KeyLeft, "right": tea.KeyRight}

func (u *uiTest) send(k tea.Key) {
	u.t.Helper()
	u.p.Send(tea.KeyPressMsg(k))
	u.settle()
}

func (u *uiTest) press(keys ...string) *uiTest {
	u.t.Helper()
	for _, k := range keys {
		switch {
		case k == "space":
			u.send(tea.Key{Code: ' ', Text: " "})
		case k == "shift+tab":
			u.send(tea.Key{Code: tea.KeyTab, Mod: tea.ModShift})
		case strings.HasPrefix(k, "ctrl+"):
			u.send(tea.Key{Code: rune(k[5]), Mod: tea.ModCtrl})
		case keyCodes[k] != 0:
			u.send(tea.Key{Code: keyCodes[k]})
		default:
			u.typeText(k)
		}
	}
	return u
}

func (u *uiTest) typeText(s string) *uiTest {
	u.t.Helper()
	for _, r := range s {
		u.p.Send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	u.settle()
	return u
}

func (u *uiTest) paste(s string) *uiTest {
	u.t.Helper()
	u.p.Send(tea.PasteMsg{Content: s})
	u.settle()
	return u
}

func (u *uiTest) until(what string, ok func(screen string) bool) *uiTest {
	u.t.Helper()
	for end := time.Now().Add(20 * time.Second); ; {
		u.sync()
		if ok(u.screen()) {
			u.settle()
			return u
		}
		if time.Now().After(end) {
			u.t.Fatalf("%s; the screen is:\n%s", what, u.screen())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// has finds text that may be broken into lines.
func has(screen, text string) bool {
	return strings.Contains(screen, text) || strings.Contains(strings.Join(strings.Fields(screen), " "), text)
}

func (u *uiTest) wait(texts ...string) *uiTest {
	u.t.Helper()
	for _, text := range texts {
		u.until("never saw "+text, func(s string) bool { return has(s, text) })
	}
	return u
}

func (u *uiTest) gone(text string) *uiTest {
	u.t.Helper()
	return u.until("still see "+text, func(s string) bool { return !strings.Contains(s, text) })
}

func (u *uiTest) never(texts ...string) *uiTest {
	u.t.Helper()
	for _, text := range texts {
		if strings.Contains(u.screen(), text) {
			u.t.Errorf("%q is on the screen:\n%s", text, u.screen())
		}
	}
	return u
}

// line returns the first line on the screen that holds text.
func (u *uiTest) line(text string) string {
	for _, l := range strings.Split(u.screen(), "\n") {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

func (u *uiTest) job(name string) config.Job {
	u.t.Helper()
	c, _ := u.w.Settings()
	return c.Jobs[name]
}

// setUp gives the server a name, a destination and the enabled job "shop", with a database and files.
func setUp(t *testing.T, w *testkit.World) *manage.Manager {
	t.Helper()
	ctx, m := context.Background(), newManager(t, w)
	_, err := m.SetServer(func(c *config.Config) error { return engine.SetupIdentity(c, "web") })
	must(t, err)
	must(t, m.SaveDestination(ctx, "main", config.Destination{Type: "s3", Bucket: "b"}, config.S3Keys{AccessKeyID: "ID", SecretAccessKey: "s3-secret"}))
	addJob(t, w, m, "shop", nil)
	return m
}

func addJob(t *testing.T, w *testkit.World, m *manage.Manager, name string, change func(*manage.JobChange)) {
	t.Helper()
	ch := manage.JobChange{
		Job: config.Job{Enabled: true, Schedule: "0 2 * * *", Destinations: []string{"main"}, Retention: config.DefaultRetention(),
			Encryption: config.Encryption{Mode: "password", Saved: true},
			Sources: []config.Source{{Name: "db", Type: "mysql", Host: "localhost", User: "bob", Databases: []string{"shop"}},
				{Name: "files", Type: "files", Paths: []string{w.Files}}}},
		DBPasswords: map[string]string{"db": "db-secret"}, BackupPassword: backupSecret,
	}
	if change != nil {
		change(&ch)
	}
	must(t, m.SaveJob(context.Background(), name, ch, true))
}

func workIsEmpty(t *testing.T, w *testkit.World) {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(w.Paths().StateDir, "work"))
	if len(entries) != 0 {
		t.Errorf("the work folder holds %v", entries)
	}
}
