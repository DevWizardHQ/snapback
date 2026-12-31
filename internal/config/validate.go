package config

import (
	"errors"
	"fmt"
	"net/mail"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/robfig/cron/v3"
)

const CurrentVersion = 3

var containerRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

var nameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func ValidName(s string) bool { return nameRule.MatchString(s) }

func checkName(kind, s string) error {
	if !ValidName(s) {
		return fmt.Errorf("%s %q: use 1 to 40 lower-case letters, digits and dashes", kind, s)
	}
	return nil
}

// cronField leaves out what the parser allows but classic cron may not: "?" and "5/15".
var cronField = regexp.MustCompile(`(?i)^(\*(/\d+)?|[0-9a-z]+(-[0-9a-z]+(/\d+)?)?)(,(\*(/\d+)?|[0-9a-z]+(-[0-9a-z]+(/\d+)?)?))*$`)

var daysTo7 = regexp.MustCompile(`^(\d)-7(?:/(\d+))?$`)

// sundayAsZero rewrites day 7, which cron accepts for Sunday and the parser does not.
func sundayAsZero(field string) string {
	parts := strings.Split(field, ",")
	for i, p := range parts {
		if p == "7" {
			parts[i] = "0"
		}
		m := daysTo7.FindStringSubmatch(p)
		if m == nil {
			continue
		}
		from, _ := strconv.Atoi(m[1])
		step, _ := strconv.Atoi(m[2])
		if m[2] != "" && step == 0 {
			continue
		}
		var days []string
		for d := from; d <= 7; d += max(step, 1) {
			days = append(days, strconv.Itoa(d%7))
		}
		if len(days) > 0 {
			parts[i] = strings.Join(days, ",")
		}
	}
	return strings.Join(parts, ",")
}

func ParseSchedule(spec string) (cron.Schedule, error) {
	if len(strings.Fields(spec)) != 5 || strings.ContainsAny(spec, "\n\r%=") {
		return nil, fmt.Errorf("schedule %q: expected five cron fields, such as \"0 2 * * *\"", spec)
	}
	fields := strings.Fields(spec)
	for _, f := range fields {
		if !cronField.MatchString(f) {
			return nil, fmt.Errorf("schedule %q: %q is not something every cron understands", spec, f)
		}
	}
	fields[4] = sundayAsZero(fields[4])
	s, err := cron.ParseStandard(strings.Join(fields, " "))
	if err != nil {
		return nil, fmt.Errorf("schedule %q: %w", spec, err)
	}
	return s, nil
}

func (c Config) Validate() error {
	if c.Server.Name != "" {
		if err := checkName("server name", c.Server.Name); err != nil {
			return err
		}
	}
	for _, name := range sortedKeys(c.Destinations) {
		if err := checkName("destination name", name); err != nil {
			return err
		}
		if err := c.Destinations[name].validate(); err != nil {
			return fmt.Errorf("destination %s: %w", name, err)
		}
	}
	for _, name := range sortedKeys(c.Jobs) {
		if err := checkName("job name", name); err != nil {
			return err
		}
		if err := c.validateJob(c.Jobs[name]); err != nil {
			return fmt.Errorf("job %s: %w", name, err)
		}
	}
	for _, ch := range c.Notify {
		if err := checkName("notification name", ch.Name); err != nil {
			return err
		}
		if err := ch.validate(); err != nil {
			return fmt.Errorf("notification %s: %w", ch.Name, err)
		}
	}
	return nil
}

var chatRule = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z0-9_]+)$`)

func (c Channel) validate() error {
	switch c.Type {
	case "slack", "discord", "webhook":
		return nil
	case "telegram":
		if !chatRule.MatchString(c.Chat) {
			return fmt.Errorf("chat %q: use the number of a chat, or @ and the name of a channel", c.Chat)
		}
		return nil
	case "email":
	default:
		return fmt.Errorf("unknown type %q", c.Type)
	}
	switch {
	case c.Host == "" || strings.ContainsAny(c.Host, " /\r\n\t@"):
		return errors.New("enter the name of the mail server, such as smtp.example.com")
	case c.Port < 0 || c.Port > 65535:
		return errors.New("the port is a number up to 65535")
	case !slices.Contains([]string{"starttls", "tls", "none"}, c.Security):
		return fmt.Errorf("security %q: use starttls, tls or none", c.Security)
	case c.Security == "none" && c.User != "" && !LocalHost(c.Host):
		return errors.New("a password is only sent over an encrypted connection; use starttls or tls")
	case len(c.To) == 0:
		return errors.New("enter at least one receiver")
	}
	for _, a := range append([]string{c.From}, c.To...) {
		if _, err := mail.ParseAddress(a); err != nil {
			return fmt.Errorf("%q is not an email address", a)
		}
	}
	return nil
}

func (d Destination) validate() error {
	switch d.Type {
	case "s3":
	case "rclone":
		if d.Remote == "" || strings.ContainsAny(d.Remote, ":/,\n") {
			return errors.New("remote: enter the name of an existing rclone remote")
		}
	default:
		return fmt.Errorf("unknown type %q", d.Type)
	}
	if d.Bucket == "" {
		return errors.New("bucket is empty")
	}
	if d.Path != "" && (path.Clean(d.Path) != d.Path || path.IsAbs(d.Path) || d.Path == ".." || strings.HasPrefix(d.Path, "../")) {
		return fmt.Errorf("path %q must be a plain relative path", d.Path)
	}
	return nil
}

func (c Config) validateJob(j Job) error {
	if len(j.Sources) == 0 {
		return errors.New("needs at least one source")
	}
	seen := map[string]bool{}
	for _, s := range j.Sources {
		if err := checkName("source name", s.Name); err != nil {
			return err
		}
		if seen[s.Name] {
			return fmt.Errorf("source %s is listed twice", s.Name)
		}
		seen[s.Name] = true
		if err := s.validate(); err != nil {
			return fmt.Errorf("source %s: %w", s.Name, err)
		}
	}
	if len(j.Destinations) == 0 {
		return errors.New("needs a destination")
	}
	for i, name := range j.Destinations {
		if _, ok := c.Destinations[name]; !ok {
			return fmt.Errorf("destination %q does not exist", name)
		}
		if slices.Contains(j.Destinations[:i], name) {
			return fmt.Errorf("destination %s is listed twice", name)
		}
		for _, other := range j.Destinations[:i] {
			if c.Destinations[other].place() == c.Destinations[name].place() {
				return fmt.Errorf("destinations %s and %s are the same place", other, name)
			}
		}
	}
	for _, name := range sortedKeys(j.CopyRetention) {
		if !slices.Contains(j.Destinations[1:], name) {
			return fmt.Errorf("copy_retention: %q is not another destination of this job", name)
		}
		if err := j.CopyRetention[name].Validate(); err != nil {
			return fmt.Errorf("destination %s: %w", name, err)
		}
	}
	if m := j.Commands.Minutes; m < 0 || m > 24*60 {
		return errors.New("commands: the time limit is 1 to 1440 minutes")
	}
	if c := j.Commands; strings.ContainsRune(c.Before+c.Success+c.Failure+c.Always, 0) {
		return errors.New("commands: a command has a character that is not text")
	}
	if err := j.validateTest(); err != nil {
		return fmt.Errorf("restore test: %w", err)
	}
	if j.Schedule != "" {
		if _, err := ParseSchedule(j.Schedule); err != nil {
			return err
		}
	}
	switch j.Encryption.Mode {
	case "password":
	case "key":
		if err := crypt.ValidRecipient(j.Encryption.Recipient); err != nil {
			return fmt.Errorf("encryption public key: %w", err)
		}
	default:
		return fmt.Errorf("encryption mode %q: use \"password\" or \"key\"", j.Encryption.Mode)
	}
	return j.Retention.Validate()
}

func (j Job) validateTest() error {
	if j.Test.Schedule != "" {
		if _, err := ParseSchedule(j.Test.Schedule); err != nil {
			return err
		}
		if j.Encryption.Mode == "key" && !slices.ContainsFunc(j.Sources, func(s Source) bool { return !s.IsFiles() }) {
			return errors.New("without the private key only databases can be tested on a schedule, and this job has none")
		}
	}
	s := j.Test.Server
	if s == nil {
		return nil
	}
	if !slices.Contains([]string{"mysql", "mariadb", "postgresql", "mongodb"}, s.Type) {
		return fmt.Errorf("a test server cannot be of type %q", s.Type)
	}
	if s.Container != "" && !containerRule.MatchString(s.Container) {
		return fmt.Errorf("container %q is not a valid name", s.Container)
	}
	family := func(kind string) string { return strings.Replace(kind, "mariadb", "mysql", 1) }
	for _, o := range j.Sources {
		if !o.IsFiles() && o.Type != "redis" && o.Type != "sqlite" && family(o.Type) != family(s.Type) {
			return fmt.Errorf("the test server is of type %s, and source %s of type %s; put it in a job of its own", s.Type, o.Name, o.Type)
		}
	}
	return nil
}

func (s Source) validate() error {
	switch s.Type {
	case "mysql", "mariadb", "postgresql", "mongodb", "redis", "sqlite":
		if s.Container != "" && !containerRule.MatchString(s.Container) {
			return fmt.Errorf("container %q is not a valid name", s.Container)
		}
		if s.Type == "redis" {
			if !s.All || len(s.Databases) > 0 {
				return errors.New("Redis can only be backed up as a whole")
			}
			return nil
		}
		if s.Type == "sqlite" {
			if s.All || s.Container != "" || s.Host+s.Socket+s.User != "" || s.Port != 0 {
				return errors.New("SQLite has only databases: the full paths of its files")
			}
			for _, p := range s.Databases {
				if !filepath.IsAbs(p) {
					return fmt.Errorf("database %q must be a full path", p)
				}
			}
		}
		if len(s.Databases) == 0 && !s.All {
			return errors.New("databases: choose at least one, or all")
		}
		names := slices.Sorted(slices.Values(s.Databases))
		if len(slices.Compact(names)) != len(s.Databases) {
			return errors.New("databases: one is named twice")
		}
	case "files":
		if len(s.Paths) == 0 {
			return errors.New("paths: choose at least one")
		}
		for _, p := range s.Paths {
			if !filepath.IsAbs(p) {
				return fmt.Errorf("path %q must be absolute", p)
			}
		}
	default:
		return fmt.Errorf("unknown type %q", s.Type)
	}
	return nil
}

func (r Retention) Validate() error {
	counts := []int{r.Last, r.Daily, r.Weekly, r.Monthly, r.Yearly, r.KeepAllDays}
	total := 0
	for _, n := range counts {
		if n < 0 {
			return errors.New("retention numbers cannot be negative")
		}
		total += n
	}
	if r.MaxSizeMB < 0 {
		return errors.New("retention size limit cannot be negative")
	}
	if total == 0 {
		return errors.New("retention would keep nothing: set at least one number")
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
