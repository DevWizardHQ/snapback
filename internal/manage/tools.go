package manage

import (
	"context"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/dbdump"
	"github.com/DevWizardHQ/snapback/internal/storage"
)

// Tool is a program that is missing, or too old.
type Tool struct {
	Name, Problem string
	Command       string // installs it; empty when Snapback knows none
}

type packager struct {
	program, install string
	packages         map[string]string
}

var packagers = []packager{
	{"apt-get", "SUDOapt-get update && SUDOapt-get install -y ", map[string]string{"rclone": "rclone", "crontab": "cron",
		"mysql": "default-mysql-client", "mariadb": "mariadb-client", "postgresql": "postgresql-client", "redis": "redis-tools", "sqlite": "sqlite3"}},
	{"dnf", "SUDOdnf install -y ", redHat},
	{"yum", "SUDOyum install -y ", redHat},
	{"apk", "SUDOapk add ", map[string]string{"rclone": "rclone", "mysql": "mysql-client", "mariadb": "mariadb-client", "postgresql": "postgresql-client",
		"redis": "redis", "sqlite": "sqlite"}},
	{"pacman", "SUDOpacman -S --noconfirm ", map[string]string{"rclone": "rclone", "crontab": "cronie",
		"mysql": "mariadb-clients", "mariadb": "mariadb-clients", "postgresql": "postgresql", "redis": "valkey", "sqlite": "sqlite"}},
	{"zypper", "SUDOzypper --non-interactive install ", map[string]string{"rclone": "rclone", "crontab": "cronie",
		"mysql": "mariadb-client", "mariadb": "mariadb-client", "postgresql": "postgresql", "redis": "redis", "sqlite": "sqlite3"}},
	{"brew", "brew install ", map[string]string{"rclone": "rclone", "mysql": "mysql-client", "mariadb": "mariadb", "postgresql": "libpq", "redis": "redis",
		"sqlite": "sqlite", "mongodb": "mongodb/brew/mongodb-database-tools mongosh"}},
}

var redHat = map[string]string{"rclone": "rclone", "crontab": "cronie", "mysql": "mysql", "mariadb": "mariadb", "postgresql": "postgresql",
	"redis": "redis", "sqlite": "sqlite"}

const rcloneInstaller = "curl -fsSL https://rclone.org/install.sh | SUDObash"

// MissingTools looks for what every backup needs, and for the clients of these kinds of databases.
func (m *Manager) MissingTools(ctx context.Context, kinds ...string) (out []Tool) {
	if err := storage.CheckTool(ctx, m.Eng.Runner); err != nil {
		t := Tool{Name: "rclone", Problem: err.Error()}
		if m.Eng.Runner.Look("rclone") != nil {
			t.Command = m.installs("rclone")
		} else {
			t.Command = m.sudo(m.rcloneScript())
		}
		out = append(out, t)
	}
	if m.Eng.Runner.Look("crontab") != nil {
		out = append(out, Tool{"crontab", "crontab is not installed", m.installs("crontab")})
	}
	return append(out, m.MissingClients(kinds...)...)
}

func (m *Manager) MissingClients(kinds ...string) (out []Tool) {
	for _, kind := range kinds {
		if kind == dbdump.Docker {
			if m.Eng.Runner.Look(kind) != nil {
				out = append(out, Tool{kind, "docker is not installed", ""})
			}
			continue
		}
		d, err := dbdump.Open(dbdump.Conn{Type: kind}, m.Eng.Runner)
		if err == nil {
			err = d.Tools()
		}
		if err != nil {
			problem, _, _ := strings.Cut(err.Error(), ";")
			out = append(out, Tool{kind, problem, m.installs(kind)})
		}
	}
	return out
}

func (m *Manager) installs(name string) string {
	for _, p := range packagers {
		if m.Eng.Runner.Look(p.program) != nil {
			continue
		}
		pkg := p.packages[name]
		if pkg == "" || p.program == "brew" && m.Eng.Paths.Root {
			return ""
		}
		command := p.install + pkg
		// Red Hat has rclone only in EPEL.
		if name == "rclone" && (p.program == "dnf" || p.program == "yum") {
			command += " || { " + m.rcloneScript() + "; }"
		}
		return m.sudo(command)
	}
	if name == "rclone" {
		return m.sudo(m.rcloneScript())
	}
	return ""
}

// rcloneScript also installs what that script needs itself.
func (m *Manager) rcloneScript() string {
	var need []string
	for _, tool := range []string{"curl", "unzip"} {
		if m.Eng.Runner.Look(tool) != nil {
			need = append(need, tool)
		}
	}
	if len(need) > 0 {
		for _, p := range packagers {
			if m.Eng.Runner.Look(p.program) == nil {
				return p.install + strings.Join(need, " ") + " && " + rcloneInstaller
			}
		}
	}
	return rcloneInstaller
}

// sudo makes the command one that works for this user.
func (m *Manager) sudo(command string) string {
	switch {
	case m.Eng.Paths.Root:
		return strings.ReplaceAll(command, "SUDO", "")
	case strings.Contains(command, "SUDO") && m.Eng.Runner.Look("sudo") != nil:
		return ""
	}
	return strings.ReplaceAll(command, "SUDO", "sudo ")
}
