// Package config holds the settings and secrets files.
package config

import (
	"maps"
	"slices"
	"time"
)

type Config struct {
	Version      int                    `toml:"version"`
	WorkDir      string                 `toml:"work_dir,omitempty"`
	Server       Server                 `toml:"server"`
	Destinations map[string]Destination `toml:"destinations,omitempty"`
	Jobs         map[string]Job         `toml:"jobs,omitempty"`
	Notify       []Channel              `toml:"notify,omitempty"`
}

type Server struct {
	Name      string `toml:"name"`
	ID        string `toml:"id"`
	MachineID string `toml:"machine_id,omitempty"`
}

type Destination struct {
	Type     string `toml:"type"`
	Provider string `toml:"provider,omitempty"`
	Region   string `toml:"region,omitempty"`
	Endpoint string `toml:"endpoint,omitempty"`
	Remote   string `toml:"remote,omitempty"`
	Bucket   string `toml:"bucket"`
	Path     string `toml:"path,omitempty"`
}

type Source struct {
	Name           string   `toml:"name"`
	Type           string   `toml:"type"`
	Host           string   `toml:"host,omitempty"`
	Port           int      `toml:"port,omitempty"`
	Socket         string   `toml:"socket,omitempty"`
	Container      string   `toml:"container,omitempty"`
	User           string   `toml:"user,omitempty"`
	Databases      []string `toml:"databases,omitempty"`
	All            bool     `toml:"all,omitempty"`
	Paths          []string `toml:"paths,omitempty"`
	Exclude        []string `toml:"exclude,omitempty"`
	FollowSymlinks bool     `toml:"follow_symlinks,omitempty"`
}

// DatabaseTypes are the kinds of databases a source can have.
var DatabaseTypes = []string{"mysql", "mariadb", "postgresql", "mongodb", "redis", "sqlite"}

func (s Source) IsFiles() bool { return s.Type == "files" }

type Job struct {
	Enabled       bool       `toml:"enabled"`
	Schedule      string     `toml:"schedule,omitempty"`
	Destinations  []string   `toml:"destinations"`
	NotifySuccess bool       `toml:"notify_success,omitempty"`
	V1Prefix      string     `toml:"v1_prefix,omitempty"`
	Encryption    Encryption `toml:"encryption"`
	Retention     Retention  `toml:"retention"`
	// CopyRetention holds the rules of other destinations that differ from Retention.
	CopyRetention map[string]Retention `toml:"copy_retention,omitempty"`
	Since         time.Time            `toml:"since,omitempty"` // when it was last enabled or its schedule changed
	Sources       []Source             `toml:"sources"`
}

// Rules are the retention rules for one of the job's destinations.
func (j Job) Rules(destination string) Retention {
	if r, ok := j.CopyRetention[destination]; ok {
		return r
	}
	return j.Retention
}

// WithRules sets the retention rules for one of the job's destinations.
func (j Job) WithRules(destination string, r Retention) Job {
	j.CopyRetention = maps.Clone(j.CopyRetention)
	switch {
	case destination == "" || destination == j.Destinations[0]:
		j.Retention = r
	case r == j.Retention:
		delete(j.CopyRetention, destination)
	default:
		if j.CopyRetention == nil {
			j.CopyRetention = map[string]Retention{}
		}
		j.CopyRetention[destination] = r
	}
	return j.tidy()
}

// WithDestinations replaces the destinations; the first one is the main one.
func (j Job) WithDestinations(names []string) Job {
	j.Destinations = names
	j.CopyRetention = maps.Clone(j.CopyRetention)
	maps.DeleteFunc(j.CopyRetention, func(name string, _ Retention) bool { return !slices.Contains(names[1:], name) })
	return j.tidy()
}

func (j Job) tidy() Job {
	if len(j.CopyRetention) == 0 {
		j.CopyRetention = nil
	}
	return j
}

type Encryption struct {
	Mode      string `toml:"mode"`
	Recipient string `toml:"recipient,omitempty"`
	Saved     bool   `toml:"saved,omitempty"`
}

type Retention struct {
	Last        int   `toml:"last"`
	Daily       int   `toml:"daily"`
	Weekly      int   `toml:"weekly"`
	Monthly     int   `toml:"monthly"`
	Yearly      int   `toml:"yearly"`
	KeepAllDays int   `toml:"keep_all_days,omitempty"`
	MaxSizeMB   int64 `toml:"max_size_mb,omitempty"`
}

func DefaultRetention() Retention {
	return Retention{Last: 3, Daily: 7, Weekly: 4, Monthly: 12, Yearly: 3}
}

type Channel struct {
	Name string `toml:"name"`
	Type string `toml:"type"`
}

type Secrets struct {
	SafetyKey string              `toml:"safety_key,omitempty"`
	S3        map[string]S3Keys   `toml:"s3,omitempty"`
	Databases map[string]string   `toml:"databases,omitempty"`
	Passwords map[string][]string `toml:"passwords,omitempty"`
	V1Zip     map[string]string   `toml:"v1_zip,omitempty"`
	Webhooks  map[string]string   `toml:"webhooks,omitempty"`
}

type S3Keys struct {
	AccessKeyID     string `toml:"access_key_id"`
	SecretAccessKey string `toml:"secret_access_key"`
}

// AddPassword makes password the current one of a job. The earlier ones stay, because older backups need them.
func (s *Secrets) AddPassword(job string, password string) {
	s.keepPasswords(job, []string{password}, s.Passwords[job])
}

func (s *Secrets) keepPasswords(job string, first, then []string) {
	all := slices.Clone(first)
	for _, p := range then {
		if !slices.Contains(all, p) {
			all = append(all, p)
		}
	}
	if s.Passwords == nil {
		s.Passwords = map[string][]string{}
	}
	s.Passwords[job] = all
}

// Replace takes over the secrets of another file, but keeps what backups on this server still need.
func (s *Secrets) Replace(with Secrets) {
	old := *s
	*s = with
	for job, passwords := range old.Passwords {
		s.keepPasswords(job, with.Passwords[job], passwords)
	}
	if old.SafetyKey != "" {
		s.SafetyKey = old.SafetyKey
	}
}

func (s Secrets) All() []string {
	out := []string{s.SafetyKey}
	for _, k := range s.S3 {
		out = append(out, k.SecretAccessKey)
	}
	for _, list := range s.Passwords {
		out = append(out, list...)
	}
	for _, m := range []map[string]string{s.Databases, s.V1Zip, s.Webhooks} {
		for _, v := range m {
			out = append(out, v)
		}
	}
	return out
}
