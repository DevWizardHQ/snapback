// Package v1 reads what Snapback v1 left on a server: settings, cron line and ZIPs.
package v1

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/paths"
	"github.com/DevWizardHQ/snapback/internal/runner"
	"github.com/DevWizardHQ/snapback/internal/schedule"
)

const (
	JobName         = "main"
	DestinationName = "main"
	ChannelName     = "main"
)

type Found struct {
	ConfigPath, CronLine, Schedule string
	User                           bool
}

type Imported struct {
	Destination   config.Destination
	Job           config.Job
	Channel       config.Channel
	Secrets       config.Secrets
	NeedsPassword bool
	Warnings      []string
}

var cronLine = regexp.MustCompile(`^\s*(\S+\s+\S+\s+\S+\s+\S+\s+\S+)\s+\S*snapback\S* backup >>`)

// Detect returns nil when there is no v1 install.
func Detect(ctx context.Context, p paths.Paths, r runner.Runner) (*Found, error) {
	f := &Found{ConfigPath: filepath.Join(p.ConfigDir, "config.conf"), User: !p.Root}
	if _, err := os.Stat(f.ConfigPath); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if r.Look("crontab") != nil {
		return f, nil
	}
	text, err := schedule.ReadCrontab(ctx, r)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(text, "\n") {
		if m := cronLine.FindStringSubmatch(line); m != nil {
			f.CronLine, f.Schedule = line, m[1]
		}
	}
	return f, nil
}

func RemoveCronLine(ctx context.Context, f Found, r runner.Runner) error {
	if f.CronLine == "" {
		return nil
	}
	text, err := schedule.ReadCrontab(ctx, r)
	if err != nil {
		return err
	}
	lines := strings.Split(text, "\n")
	kept := slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return l == f.CronLine })
	if len(kept) == len(lines) {
		return nil
	}
	return schedule.WriteCrontab(ctx, r, strings.Join(kept, "\n"))
}

var variables = []string{"RCLONE_REMOTE", "S3_BUCKET", "S3_PATH_PREFIX", "DB_DRIVER", "DB_HOST", "DB_PORT", "DB_NAME", "DB_USER",
	"DB_PASSWORD", "DB_MULTIPLE", "BACKUP_PREFIX", "BACKUP_DATABASE", "BACKUP_FILES", "ZIP_PASSWORD", "FOLLOW_SYMLINKS", "WEBHOOK_URL",
	"KEEP_ALL_BACKUPS_FOR_DAYS", "KEEP_DAILY_BACKUPS_FOR_DAYS", "KEEP_WEEKLY_BACKUPS_FOR_WEEKS", "KEEP_MONTHLY_BACKUPS_FOR_MONTHS",
	"KEEP_YEARLY_BACKUPS_FOR_YEARS", "DELETE_OLDEST_WHEN_EXCEEDS_MB"}

var placeholders = []string{"your_password", "your-bucket-name", "change-this-password", "your_database", "your_user", "your-secure-password"}

type settings struct {
	value            map[string]string
	include, exclude []string
}

func safeOwner(owner uint32, me int) bool { return owner == 0 || int(owner) == me }

// The v1 file is a bash script, so whoever can write it can run commands as us.
func checkOwner(file string) error {
	st, err := os.Stat(file)
	if err != nil {
		return err
	}
	forbidden := fs.FileMode(0o002)
	if os.Geteuid() == 0 {
		forbidden = 0o022
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if st.Mode().Perm()&forbidden != 0 || !ok || !safeOwner(sys.Uid, os.Geteuid()) {
		return fmt.Errorf("%s was not read, because other users can change it; check its contents, then make it yours and set mode 600", file)
	}
	return nil
}

func read(ctx context.Context, file string, r runner.Runner) (settings, error) {
	s := settings{value: map[string]string{}}
	if err := checkOwner(file); err != nil {
		return s, err
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return s, err
	}
	script := `. "$1" >/dev/null 2>&1 || exit 9` + "\n"
	for _, v := range variables {
		script += `printf '%s\0' "$` + v + `"` + "\n"
	}
	for _, a := range []string{"FILES_INCLUDE", "FILES_EXCLUDE"} {
		script += `printf '%s\0' "${#` + a + `[@]}" "${` + a + `[@]}"` + "\n"
	}
	home, _ := os.UserHomeDir()
	var out bytes.Buffer
	err = r.Run(ctx, runner.Cmd{Name: "env", Stdout: &out,
		Args: []string{"-i", "PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + home, "bash", "--noprofile", "--norc", "-c", script, "snapback", abs}})
	if err != nil {
		return s, fmt.Errorf("the v1 settings in %s cannot be read", file)
	}
	fields := strings.Split(out.String(), "\x00")
	for _, v := range variables {
		s.value[v], fields = fields[0], fields[1:]
	}
	for _, list := range []*[]string{&s.include, &s.exclude} {
		n, err := strconv.Atoi(fields[0])
		if err != nil || n >= len(fields) {
			return s, fmt.Errorf("the v1 settings in %s cannot be read", file)
		}
		// bash prints one empty field for an empty list.
		*list = slices.DeleteFunc(slices.Clone(fields[1:n+1]), func(p string) bool { return strings.TrimSpace(p) == "" })
		fields = fields[max(n, 1)+1:]
	}
	return s, nil
}

func (s settings) number(name string, fallback int) (int, error) {
	text := strings.TrimSpace(s.value[name])
	if text == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s: %q is not a number", name, text)
	}
	return n, nil
}

func Import(ctx context.Context, file string, r runner.Runner) (Imported, error) {
	var out Imported
	s, err := read(ctx, file, r)
	if err != nil {
		return out, err
	}
	v := s.value
	files, databases := v["BACKUP_FILES"] == "true", v["BACKUP_DATABASE"] != "false" && v["DB_DRIVER"] != "none"
	for _, name := range variables {
		unused := strings.HasPrefix(name, "DB_") && !databases || name == "DB_NAME" && v["DB_MULTIPLE"] != ""
		if !unused && slices.Contains(placeholders, v[name]) {
			return out, fmt.Errorf("%s still has its example value; set it in %s first", name, file)
		}
	}
	for _, name := range []string{"RCLONE_REMOTE", "S3_BUCKET"} {
		if v[name] == "" {
			return out, fmt.Errorf("%s is empty in %s", name, file)
		}
	}
	out.Destination = config.Destination{Type: "rclone", Remote: strings.TrimSuffix(v["RCLONE_REMOTE"], ":"), Bucket: v["S3_BUCKET"]}
	if p := strings.Trim(path.Clean("/"+v["S3_PATH_PREFIX"]), "/"); p != "" {
		out.Destination.Path = p
	}
	out.Secrets = config.Secrets{Databases: map[string]string{}, Passwords: map[string][]string{}, V1Zip: map[string]string{}, Webhooks: map[string]string{}}
	out.Job = config.Job{Destinations: []string{DestinationName}, V1Prefix: v["BACKUP_PREFIX"], Encryption: config.Encryption{Mode: "password"}}
	if out.Job.V1Prefix == "" {
		out.Job.V1Prefix = "backup"
	}
	if databases {
		src, err := s.database()
		if err != nil {
			return out, err
		}
		out.Job.Sources = append(out.Job.Sources, src)
		out.Secrets.Databases[JobName+"/"+src.Name] = v["DB_PASSWORD"]
	}
	if files {
		out.Job.Sources = append(out.Job.Sources, config.Source{Name: "files", Type: "files", Paths: s.include, Exclude: s.exclude,
			FollowSymlinks: v["FOLLOW_SYMLINKS"] == "true"})
	}
	if len(out.Job.Sources) == 0 {
		return out, errors.New("the v1 settings back up neither databases nor files")
	}
	if out.Job.Retention, err = s.retention(); err != nil {
		return out, err
	}
	if zip := v["ZIP_PASSWORD"]; zip != "" {
		out.Secrets.Passwords[JobName] = []string{zip}
		out.Secrets.V1Zip[JobName] = zip
	} else {
		out.NeedsPassword = true
	}
	if hook := v["WEBHOOK_URL"]; hook != "" {
		out.Channel = config.Channel{Name: ChannelName, Type: channelType(hook)}
		out.Secrets.Webhooks[ChannelName] = hook
		out.Job.NotifySuccess = true
	}
	out.Warnings = []string{"v1 kept its passwords in a file other users could read, and showed the ZIP password in the process list; " +
		"change these passwords: database, ZIP, webhook address"}
	return out, nil
}

func (s settings) database() (config.Source, error) {
	src := config.Source{Name: "db", Type: s.value["DB_DRIVER"], Host: s.value["DB_HOST"], User: s.value["DB_USER"]}
	fallback := 3306
	if src.Type == "postgres" || src.Type == "postgresql" {
		src.Type, fallback = "postgresql", 5432
	}
	var err error
	if src.Port, err = s.number("DB_PORT", fallback); err != nil {
		return src, err
	}
	names := s.value["DB_MULTIPLE"]
	if names == "" {
		names = s.value["DB_NAME"]
	}
	if names == "*" {
		src.All = true
		return src, nil
	}
	for _, n := range strings.Split(names, ",") {
		if n = strings.TrimSpace(n); n != "" {
			src.Databases = append(src.Databases, n)
		}
	}
	return src, nil
}

func (s settings) retention() (config.Retention, error) {
	r := config.Retention{Last: 3}
	var size int
	for _, f := range []struct {
		name     string
		fallback int
		to       *int
	}{
		{"KEEP_ALL_BACKUPS_FOR_DAYS", 7, &r.KeepAllDays},
		{"KEEP_DAILY_BACKUPS_FOR_DAYS", 16, &r.Daily},
		{"KEEP_WEEKLY_BACKUPS_FOR_WEEKS", 8, &r.Weekly},
		{"KEEP_MONTHLY_BACKUPS_FOR_MONTHS", 4, &r.Monthly},
		{"KEEP_YEARLY_BACKUPS_FOR_YEARS", 2, &r.Yearly},
		{"DELETE_OLDEST_WHEN_EXCEEDS_MB", 5000, &size},
	} {
		var err error
		if *f.to, err = s.number(f.name, f.fallback); err != nil {
			return r, err
		}
	}
	r.MaxSizeMB = int64(size)
	return r, nil
}

func channelType(address string) string {
	switch {
	case strings.Contains(address, "slack.com"):
		return "slack"
	case strings.Contains(address, "discord.com"):
		return "discord"
	}
	return "webhook"
}
