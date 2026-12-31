package config

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/DevWizardHQ/snapback/internal/crypt"
	"github.com/robfig/cron/v3"
)

const CurrentVersion = 1

var nameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func ValidName(s string) bool { return nameRule.MatchString(s) }

func checkName(kind, s string) error {
	if !ValidName(s) {
		return fmt.Errorf("%s %q: use 1 to 40 lower-case letters, digits and dashes", kind, s)
	}
	return nil
}

func ParseSchedule(spec string) (cron.Schedule, error) {
	if len(strings.Fields(spec)) != 5 || strings.ContainsAny(spec, "\n\r%=") {
		return nil, fmt.Errorf("schedule %q: expected five cron fields, such as \"0 2 * * *\"", spec)
	}
	s, err := cron.ParseStandard(spec)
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
		switch ch.Type {
		case "slack", "discord", "webhook":
		default:
			return fmt.Errorf("notification %s: unknown type %q", ch.Name, ch.Type)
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
	if len(j.Destinations) > 1 {
		return errors.New("this version supports one destination per job")
	}
	if _, ok := c.Destinations[j.Destinations[0]]; !ok {
		return fmt.Errorf("destination %q does not exist", j.Destinations[0])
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

func (s Source) validate() error {
	switch s.Type {
	case "mysql", "mariadb", "postgresql":
		if len(s.Databases) == 0 && !s.All {
			return errors.New("databases: choose at least one, or all")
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
