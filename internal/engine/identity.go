package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/config"
)

var (
	platformUUID = regexp.MustCompile(`"IOPlatformUUID" = "([^"]+)"`)
	machineID    = readMachineID
)

func readMachineID() string {
	raw := ""
	if runtime.GOOS == "darwin" {
		out, _ := exec.Command("/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
		if m := platformUUID.FindSubmatch(out); m != nil {
			raw = string(m[1])
		}
	} else {
		b, _ := os.ReadFile("/etc/machine-id")
		raw = strings.TrimSpace(string(b))
	}
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("snapback " + raw))
	return hex.EncodeToString(sum[:8])
}

// SetupIdentity always makes a new ID, so backups go to a new folder.
func SetupIdentity(c *config.Config, name string) error {
	if !config.ValidName(name) {
		return fmt.Errorf("server name %q: use letters, numbers, dots, dashes and underscores", name)
	}
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	c.Server = config.Server{Name: name, ID: hex.EncodeToString(b), MachineID: machineID()}
	return nil
}

func (e *Engine) IdentityChanged(c config.Config) bool {
	now := machineID()
	return c.Server.MachineID != "" && now != "" && c.Server.MachineID != now
}
