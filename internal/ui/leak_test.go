package ui

import (
	"runtime"
	"testing"
	"time"
)

func TestNoGoroutineLeaks(t *testing.T) {
	u := shopUI(t)
	backup(t, u, "shop")
	ways := [][]string{
		{"n", "esc"}, {"e", "enter", "esc", "esc"}, {"l", "/", "esc", "esc"}, {"p", "esc"}, {"r", "enter", "esc", "esc"},
		{"enter", "enter", "esc", "x", "esc", "esc"}, {"u", "esc"},
		{"s", "enter", "enter", "esc", "esc", "down", "enter", "n", "esc", "esc", "esc"},
		{"s", "down", "down", "enter", "r", "esc", "esc", "down", "enter", "esc", "down", "enter", "esc", "down", "enter", "esc", "esc"},
	}
	walk := func(times int) {
		for range times {
			for _, keys := range ways {
				u.press(keys...).wait("KEPT")
			}
		}
	}
	walk(1)
	before := runtime.NumGoroutine()
	walk(8)
	after := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if after = runtime.NumGoroutine(); after <= before {
			return
		}
	}
	b := make([]byte, 1<<16)
	t.Errorf("%d goroutines, %d before\n%s", after, before, b[:runtime.Stack(b, true)])
}
