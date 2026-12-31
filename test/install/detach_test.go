//go:build integration

package install

import (
	"os/exec"
	"syscall"
)

// detach leaves the command without a terminal, also when the tests have one.
func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
