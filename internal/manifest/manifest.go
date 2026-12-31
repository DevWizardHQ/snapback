// Package manifest describes one backup in a small JSON file beside its archive.
package manifest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
)

const (
	Format     = 1
	Complete   = "complete"
	Partial    = "partial"
	ArchiveExt = ".tar.zst.age"
	Ext        = ".json"
	PinExt     = ".pin"
)

type Manifest struct {
	Format     int       `json:"format"`
	Snapback   string    `json:"snapback"`
	ID         string    `json:"id"`
	ServerName string    `json:"server_name"`
	ServerID   string    `json:"server_id"`
	Job        string    `json:"job"`
	Started    time.Time `json:"started"`
	Finished   time.Time `json:"finished"`
	Result     string    `json:"result"`
	Archive    string    `json:"archive"`
	Size       int64     `json:"size"`
	SHA256     string    `json:"sha256"`
	Encryption string    `json:"encryption"`
	Databases  []Item    `json:"databases,omitempty"`
	Files      []Item    `json:"files,omitempty"`
	Missing    []Failure `json:"missing,omitempty"`
	Warnings   []string  `json:"warnings,omitempty"`
}

type Item struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Type   string `json:"type,omitempty"` // of a database; empty in backups before 2.2
}

type Failure struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

var idRule = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*)_\d{4}-\d{2}-\d{2}T\d{6}Z_[0-9a-f]{6}$`)

func NewID(job string, t time.Time) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s_%s", job, t.UTC().Format("2006-01-02T150405Z"), hex.EncodeToString(b))
}

func ValidID(id string) bool { return idRule.MatchString(id) }

// Parse treats the file as untrusted: names from it are later used in paths.
func Parse(b []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("manifest: %w", err)
	}
	match := idRule.FindStringSubmatch(m.ID)
	switch {
	case m.Format > Format:
		return m, errors.New("manifest was written by a newer Snapback")
	case m.Format != Format:
		return m, fmt.Errorf("manifest format %d is unknown", m.Format)
	case match == nil || !config.ValidName(m.Job) || match[1] != m.Job:
		return m, errors.New("manifest has an invalid ID or job")
	case m.Archive != m.ID+ArchiveExt:
		return m, errors.New("manifest names a different archive")
	case !config.ValidName(m.ServerName) || !config.ValidName(m.ServerID):
		return m, errors.New("manifest has an invalid server")
	case m.Size < 0 || m.Started.IsZero():
		return m, errors.New("manifest has an invalid size or time")
	case m.Result != Complete && m.Result != Partial:
		return m, fmt.Errorf("manifest has unknown result %q", strings.ToValidUTF8(m.Result, "?"))
	}
	return m, nil
}
