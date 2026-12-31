package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogs(t *testing.T) {
	u := shopUI(t)
	var b strings.Builder
	for i := 0; b.Len() < 10<<20-100; i++ {
		what := "complete"
		if i%50 == 0 {
			what = "failed"
		}
		fmt.Fprintf(&b, "2026-12-31 02:00:00 job shop: %s %d\n", what, i)
	}
	b.WriteString("2026-12-31 03:00:00 \x1b[31mthe very last\n")
	must(t, os.WriteFile(filepath.Join(u.w.Paths().LogDir, "snapback.log"), []byte(b.String()), 0o600))
	u.press("l").wait("the very last", "complete", "/ Filter").press("/").typeText("failed").wait("failed", "Filter: failed").gone("complete")
	u.press("enter", "up").wait("failed").press("esc").wait("the very last").press("esc").wait("KEPT")
}

func TestLogsEmpty(t *testing.T) {
	u := shopUI(t)
	_ = os.Remove(filepath.Join(u.w.Paths().LogDir, "snapback.log"))
	u.press("l").wait("The log is empty")
}
