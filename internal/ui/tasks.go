package ui

import (
	"context"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/engine"
)

const shownWarnings = 20

// tasks runs what may take long. Only one function runs at a time, so there is at most one rclone.
type tasks struct {
	ctx    context.Context
	cancel context.CancelFunc
	report func(what string) error // logs a panic
	log    func(warning string)
	turn   chan struct{}
	work   sync.WaitGroup

	mu        sync.Mutex
	closed    bool
	next      int
	loads     map[int]context.CancelFunc
	stopClock func()
	stopRun   context.CancelFunc
	steps     []engine.Step
	warnings  []string
	warned    int
}

type loaded[T any] struct {
	ID    int
	Value T
	Err   error
}

type doneMsg struct {
	run int
	Err error
}

func newTasks(ctx context.Context) *tasks {
	ctx, cancel := context.WithCancel(ctx)
	return &tasks{ctx: ctx, cancel: cancel, turn: make(chan struct{}, 1), loads: map[int]context.CancelFunc{},
		report: func(what string) error { return fmt.Errorf("%s", what) }, log: func(string) {}}
}

func (t *tasks) run(ctx context.Context, f func(context.Context) error) (err error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return context.Canceled
	}
	t.work.Add(1)
	t.mu.Unlock()
	defer t.work.Done()
	select {
	case t.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-t.turn }()
	defer func() {
		if p := recover(); p != nil {
			err = t.report(fmt.Sprintf("%v\n%s", p, debug.Stack()))
		}
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return f(ctx)
}

// aside runs something small beside the other work. Nothing waits for it, except the end of the program.
func (t *tasks) aside(limit time.Duration, f func(context.Context) tea.Msg) tea.Cmd {
	return func() (msg tea.Msg) {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return nil
		}
		t.work.Add(1)
		t.mu.Unlock()
		defer t.work.Done()
		defer func() {
			if p := recover(); p != nil {
				_ = t.report(fmt.Sprintf("%v\n%s", p, debug.Stack()))
			}
		}()
		ctx, cancel := context.WithTimeout(t.ctx, limit)
		defer cancel()
		return f(ctx)
	}
}

// load runs f in the background. The screen compares the ID, so an answer that comes too late is ignored.
func load[T any](t *tasks, f func(context.Context) (T, error)) (int, tea.Cmd) {
	ctx, cancel := context.WithCancel(t.ctx)
	t.mu.Lock()
	t.next++
	id := t.next
	t.loads[id] = cancel
	t.mu.Unlock()
	return id, func() tea.Msg {
		out := loaded[T]{ID: id}
		out.Err = t.run(ctx, func(ctx context.Context) (err error) { out.Value, err = f(ctx); return err })
		if ctx.Err() != nil {
			out = loaded[T]{ID: id, Err: ctx.Err()}
		}
		cancel()
		t.mu.Lock()
		delete(t.loads, id)
		t.mu.Unlock()
		return out
	}
}

func (t *tasks) cancelLoads() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, cancel := range t.loads {
		cancel()
	}
}

// start runs the operation the person waits for. Loads give way to it.
func (t *tasks) start(f func(context.Context) error) (int, tea.Cmd) {
	t.cancelLoads()
	ctx, cancel := context.WithCancel(t.ctx)
	t.mu.Lock()
	t.stopRun, t.steps, t.warnings, t.warned = cancel, nil, nil, 0
	t.next++
	id := t.next
	t.mu.Unlock()
	return id, func() tea.Msg {
		err := t.run(ctx, f)
		cancel()
		t.mu.Lock()
		t.stopRun = nil
		t.mu.Unlock()
		return doneMsg{id, err}
	}
}

func (t *tasks) stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopRun != nil {
		t.stopRun()
	}
}

func (t *tasks) busy() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopRun != nil
}

// step keeps the newest step of each phase; the visible screen asks for them when it draws.
func (t *tasks) step(s engine.Step) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s.Phase == "warning" {
		t.log(s.Item)
		if t.warned++; len(t.warnings) < shownWarnings {
			t.warnings = append(t.warnings, s.Item)
		}
		return
	}
	if n := len(t.steps); n > 0 && t.steps[n-1].Phase == s.Phase && (t.steps[n-1].Item == s.Item || s.Phase == "prune") {
		t.steps[n-1] = s
		return
	}
	if len(t.steps) == 200 {
		t.steps = slices.Delete(t.steps, 0, 100)
	}
	t.steps = append(t.steps, s)
}

func (t *tasks) progress() (steps []engine.Step, warnings []string, warned int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.steps), slices.Clone(t.warnings), t.warned
}

// close stops everything and waits until it has cleaned up.
func (t *tasks) close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.cancel()
	t.work.Wait()
}
