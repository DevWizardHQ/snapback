package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevWizardHQ/snapback/internal/testkit"
)

// plainScreen is a screen for tests.
type plainScreen struct {
	u      *env
	name   string
	onKey  func(s *plainScreen, key string) tea.Cmd
	onMsg  func(s *plainScreen, msg tea.Msg)
	onView func()
	text   string
}

func (s *plainScreen) Init() tea.Cmd       { return nil }
func (s *plainScreen) Title() string       { return s.name }
func (s *plainScreen) Keys() []key.Binding { return []key.Binding{bind("a", "Act")} }
func (s *plainScreen) Leave() string       { return "" }
func (s *plainScreen) View(int, int) string {
	if s.onView != nil {
		s.onView()
	}
	return " body of " + s.name + "\n " + s.text
}
func (s *plainScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && s.onKey != nil {
		return s, s.onKey(s, k.String())
	}
	if s.onMsg != nil {
		s.onMsg(s, msg)
	}
	return s, nil
}

func plainUI(t *testing.T, s *plainScreen) *uiTest {
	return newUI(t, testkit.New(t), func(e *env) screen { s.u = e; return s })
}

func TestSmallWindow(t *testing.T) {
	u := plainUI(t, &plainScreen{name: "one"})
	u.wait("body of one", "a Act")
	u.p.Send(tea.WindowSizeMsg{Width: 59, Height: 14})
	u.wait("Make this window larger (at least 60×15)").never("body of one")
	u.p.Send(tea.WindowSizeMsg{Width: 80, Height: 24})
	u.wait("body of one")
}

func TestCleanText(t *testing.T) {
	got := clean("a\x1b[2Jb\nc\x07\u009bd")
	for _, r := range got {
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			t.Errorf("%q has a control character", got)
		}
	}
	for _, want := range []string{"a", "b", "c", "d"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q misses %s", got, want)
		}
	}
	if s := "বাংলা 😀"; clean(s) != s {
		t.Errorf("got %q", clean(s))
	}
}

func TestCutCountsVisibleWidth(t *testing.T) {
	for _, s := range []string{"😀😀😀😀😀😀😀😀", "বাংলা ভাষায় লেখা নাম", "\x1b[31mred and long text\x1b[0m"} {
		if got := cut(s, 10); ansi.StringWidth(got) > 10 || !strings.Contains(got, "…") {
			t.Errorf("got %q", got)
		}
	}
	if got := cut("short", 10); got != "short" {
		t.Errorf("got %q", got)
	}
}

func TestOneOperationAtATime(t *testing.T) {
	ts := newTasks(context.Background())
	defer ts.close()
	var now, most atomic.Int32
	work := func(ctx context.Context) {
		most.Store(max(most.Load(), now.Add(1)))
		defer now.Add(-1)
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	results := make(chan tea.Msg, 4)
	for range 3 {
		_, cmd := load(ts, func(ctx context.Context) (int, error) { work(ctx); return 0, ctx.Err() })
		go func() { results <- cmd() }()
	}
	time.Sleep(10 * time.Millisecond)
	_, cmd := ts.start(func(ctx context.Context) error { work(ctx); return ctx.Err() })
	go func() { results <- cmd() }()
	for range 4 {
		switch m := (<-results).(type) {
		case loaded[int]:
			if !errors.Is(m.Err, context.Canceled) {
				t.Errorf("a load ended with %v", m.Err)
			}
		case doneMsg:
			if m.Err != nil {
				t.Errorf("the operation ended with %v", m.Err)
			}
		}
	}
	if most.Load() != 1 {
		t.Errorf("%d ran at the same time", most.Load())
	}
}

func TestLateAnswerIsIgnored(t *testing.T) {
	release := make(chan struct{})
	got := func(s *plainScreen, msg tea.Msg) {
		if m, ok := msg.(loaded[string]); ok && m.Err == nil {
			s.text = m.Value
		}
	}
	second := &plainScreen{name: "two", onMsg: got}
	first := &plainScreen{name: "one", onMsg: got}
	first.onKey = func(s *plainScreen, _ string) tea.Cmd {
		_, cmd := load(s.u.tasks, func(context.Context) (string, error) { <-release; return "late answer", nil })
		return tea.Batch(cmd, push(second))
	}
	u := plainUI(t, first)
	u.press("a").wait("body of two")
	close(release)
	time.Sleep(30 * time.Millisecond)
	u.settle()
	u.never("late answer")
}

func TestEscGoesBack(t *testing.T) {
	first := &plainScreen{name: "one", onKey: func(*plainScreen, string) tea.Cmd { return push(&plainScreen{name: "two"}) }}
	u := plainUI(t, first)
	u.press("a").wait("body of two").press("esc").wait("body of one").press("esc").wait("body of one")
}

func slow(cleanup time.Duration, stopped *atomic.Bool) func(*plainScreen, string) tea.Cmd {
	return func(s *plainScreen, _ string) tea.Cmd {
		_, cmd := s.u.tasks.start(func(ctx context.Context) error {
			<-ctx.Done()
			time.Sleep(cleanup)
			stopped.Store(true)
			return ctx.Err()
		})
		return cmd
	}
}

func TestQuitAsksDuringOperation(t *testing.T) {
	var stopped atomic.Bool
	u := plainUI(t, &plainScreen{name: "one", onKey: slow(0, &stopped)})
	u.press("a", "q").wait("Stop it and quit?").press("n").gone("Stop it and quit?")
	if !u.r.env.tasks.busy() || stopped.Load() {
		t.Error("the operation was stopped")
	}
}

// inTerminal runs the program as the command does, with keys from a pipe.
func inTerminal(t *testing.T, ctx context.Context, s *plainScreen, during func(keys io.Writer)) (string, error) {
	t.Helper()
	w := testkit.New(t)
	m := newManager(t, w)
	must(t, w.Paths().Ensure())
	m.Eng.Redactor.Add("db-secret")
	r := newRoot(ctx, m)
	s.u = r.env
	r.stack = []screen{s}
	in, keys := io.Pipe()
	var out bytes.Buffer
	end := make(chan error, 1)
	go func() { end <- run(ctx, r, in, &out, tea.WithWindowSize(80, 24)) }()
	during(keys)
	select {
	case err := <-end:
		b, _ := os.ReadFile(filepath.Join(w.Paths().LogDir, "snapback.log"))
		return string(b), err
	case <-time.After(5 * time.Second):
		t.Fatal("the program did not end")
	}
	return "", nil
}

func TestQuitWaitsForCleanup(t *testing.T) {
	var stopped atomic.Bool
	_, err := inTerminal(t, context.Background(), &plainScreen{name: "one", onKey: slow(200*time.Millisecond, &stopped)}, func(keys io.Writer) {
		for _, k := range []string{"a", "q", "y"} {
			time.Sleep(50 * time.Millisecond)
			_, _ = io.WriteString(keys, k)
		}
	})
	if err != nil || !stopped.Load() {
		t.Errorf("got %v; cleaned up: %v", err, stopped.Load())
	}
}

func TestContextEndStopsEverything(t *testing.T) {
	var stopped atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	_, err := inTerminal(t, ctx, &plainScreen{name: "one", onKey: slow(50*time.Millisecond, &stopped)}, func(keys io.Writer) {
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(keys, "a")
		time.Sleep(50 * time.Millisecond)
		cancel()
	})
	if err == nil || !stopped.Load() {
		t.Errorf("got %v; the operation saw it: %v", err, stopped.Load())
	}
}

func TestPanicRestoresTerminal(t *testing.T) {
	broken := map[string]*plainScreen{
		"key":  {name: "one", onKey: func(*plainScreen, string) tea.Cmd { panic("no db-secret here") }},
		"view": {name: "one", onKey: func(s *plainScreen, _ string) tea.Cmd { s.onView = func() { panic("no db-secret here") }; return nil }},
		"load": {name: "one", onKey: func(s *plainScreen, _ string) tea.Cmd {
			_, cmd := load(s.u.tasks, func(context.Context) (int, error) { panic("no db-secret here") })
			return cmd
		}},
	}
	for name, s := range broken {
		if name == "load" {
			s.onMsg = func(s *plainScreen, msg tea.Msg) {
				if m, ok := msg.(loaded[int]); ok && m.Err != nil {
					panic(m.Err)
				}
			}
		}
		log, err := inTerminal(t, context.Background(), s, func(keys io.Writer) {
			time.Sleep(50 * time.Millisecond)
			_, _ = io.WriteString(keys, "a")
		})
		if err == nil || !strings.Contains(log, "ui_test.go") || strings.Contains(log+err.Error(), "db-secret") {
			t.Errorf("%s: got %v\n%s", name, err, log)
		}
	}
}

func TestTableScrolls(t *testing.T) {
	var tb table
	for i := range 50 {
		tb.rows = append(tb.rows, row{id: string(rune('A' + i)), cells: []string{"row", string(rune('A' + i))}})
	}
	tb.key("end")
	if got := tb.view(80, 10); !strings.Contains(got, "row  "+string(rune('A'+49))) || strings.Count(got, "\n") > 9 {
		t.Errorf("got\n%s", got)
	}
	tb.key("home")
	tb.key("down")
	if tb.selected().id != "B" {
		t.Errorf("got %+v", tb.selected())
	}
	tb.set(tb.rows[1:])
	if tb.selected().id != "B" {
		t.Errorf("the selection moved to %+v", tb.selected())
	}
	tb.set(nil)
	if tb.selected() != nil || tb.view(80, 10) != "" {
		t.Error("an empty table selects something")
	}
}

func TestDoctorScreen(t *testing.T) {
	u := shopUI(t)
	u.press("d").wait("Doctor", "✓ settings", "shop: destination main", "✓ disk")
	u.press("enter").wait("KEPT")
	u.w.Run.Lack("rclone")
	u.press("d").wait("✗ rclone", "Fix:")
}
