package manage

import (
	"context"
	"slices"
	"strings"
	"testing"
)

var managers = []string{"apt-get", "dnf", "yum", "apk", "pacman", "zypper", "brew"}

// without is what a system lacks that has only this package manager.
func without(manager string, tools ...string) []string {
	return append(slices.DeleteFunc(slices.Clone(managers), func(m string) bool { return m == manager }), tools...)
}

func TestMissingTools(t *testing.T) {
	own := "curl -fsSL https://rclone.org/install.sh | sudo bash"
	for _, c := range []struct {
		manager, kind string
		root          bool
		missing       []string
		want          []Tool
	}{
		{"apt-get", "", false, nil, nil},
		{"apt-get", "", false, []string{"rclone"}, []Tool{{"rclone", "rclone is not installed", "sudo apt-get update && sudo apt-get install -y rclone"}}},
		{"apt-get", "", true, []string{"rclone"}, []Tool{{"rclone", "rclone is not installed", "apt-get update && apt-get install -y rclone"}}},
		{"apt-get", "mysql", false, []string{"crontab", "mysqldump", "mariadb-dump"}, []Tool{
			{"crontab", "crontab is not installed", "sudo apt-get update && sudo apt-get install -y cron"},
			{"mysql", "mysqldump is not installed", "sudo apt-get update && sudo apt-get install -y default-mysql-client"}}},
		{"apt-get", "mysql", false, []string{"mysqldump"}, nil},
		{"dnf", "postgresql", false, []string{"rclone", "psql"}, []Tool{
			{"rclone", "rclone is not installed", "sudo dnf install -y rclone || { " + own + "; }"},
			{"postgresql", "psql is not installed", "sudo dnf install -y postgresql"}}},
		{"yum", "", true, []string{"crontab"}, []Tool{{"crontab", "crontab is not installed", "yum install -y cronie"}}},
		{"apk", "", true, []string{"rclone", "crontab"}, []Tool{{"rclone", "rclone is not installed", "apk add rclone"}, {"crontab", "crontab is not installed", ""}}},
		{"pacman", "mariadb", false, []string{"mariadb-dump", "mysqldump"}, []Tool{{"mariadb", "mariadb-dump is not installed", "sudo pacman -S --noconfirm mariadb-clients"}}},
		{"zypper", "mysql", false, []string{"mysql", "mariadb"}, []Tool{{"mysql", "mysql is not installed", "sudo zypper --non-interactive install mariadb-client"}}},
		{"brew", "postgresql", false, []string{"pg_dump"}, []Tool{{"postgresql", "pg_dump is not installed", "brew install libpq"}}},
		{"brew", "", true, []string{"rclone"}, []Tool{{"rclone", "rclone is not installed", ""}}},
		{"none", "", false, []string{"rclone", "crontab"}, []Tool{{"rclone", "rclone is not installed", own}, {"crontab", "crontab is not installed", ""}}},
		{"dnf", "", true, []string{"rclone", "unzip"}, []Tool{{"rclone", "rclone is not installed",
			"dnf install -y rclone || { dnf install -y unzip && curl -fsSL https://rclone.org/install.sh | bash; }"}}},
		{"apt-get", "", false, []string{"rclone", "sudo"}, []Tool{{"rclone", "rclone is not installed", ""}}},
	} {
		w, m := newManager(t)
		m.Eng.Paths.Root = c.root
		w.Run.Lack(without(c.manager, c.missing...)...)
		var kinds []string
		if c.kind != "" {
			kinds = []string{c.kind}
		}
		if got := m.MissingTools(context.Background(), kinds...); !slices.Equal(got, c.want) {
			t.Errorf("%s, missing %v:\ngot  %q\nwant %q", c.manager, c.missing, got, c.want)
		}
	}
}

func TestOldRclone(t *testing.T) {
	w, m := newManager(t)
	w.Run.Rclone = "1.53.3-DEV"
	got := m.MissingTools(context.Background())
	if len(got) != 1 || !strings.Contains(got[0].Problem, "1.53.3") || !strings.Contains(got[0].Problem, "1.57.0") ||
		got[0].Command != "curl -fsSL https://rclone.org/install.sh | sudo bash" {
		t.Errorf("got %+v", got)
	}
	w.Run.Lack("curl", "unzip")
	if got := m.MissingTools(context.Background()); len(got) != 1 || !strings.HasPrefix(got[0].Command, "sudo apt-get update && sudo apt-get install -y curl unzip && curl ") {
		t.Errorf("got %+v", got)
	}
	w.Run.Rclone = "1.57.0"
	if got := m.MissingTools(context.Background()); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
}
