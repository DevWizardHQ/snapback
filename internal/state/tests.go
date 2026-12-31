package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/DevWizardHQ/snapback/internal/config"
	"github.com/DevWizardHQ/snapback/internal/paths"
)

const (
	TestGood    = "good"
	TestFailed  = "failed"
	TestSkipped = "skipped"
)

// Test is the last restore test of a job.
type Test struct {
	ID       string    `json:"id,omitempty"` // the backup that was tested
	Result   string    `json:"result"`
	Error    string    `json:"error,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
}

// TestDatabase is a database a restore test made and has not removed yet.
type TestDatabase struct {
	Job    string `json:"job"`
	Source string `json:"source"`
	Name   string `json:"name"`
}

type testFile struct {
	Last map[string]Test `json:"last,omitempty"`
	Left []TestDatabase  `json:"left,omitempty"`
}

func readTests(p paths.Paths) (testFile, error) {
	var f testFile
	b, err := os.ReadFile(filepath.Join(p.StateDir, "tests.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	return f, err
}

func changeTests(p paths.Paths, change func(*testFile)) error {
	f, err := readTests(p)
	if err != nil {
		return err
	}
	if f.Last == nil {
		f.Last = map[string]Test{}
	}
	change(&f)
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return config.WriteFile(filepath.Join(p.StateDir, "tests.json"), b)
}

// Tests has the last restore test of each job.
func Tests(p paths.Paths) (map[string]Test, error) {
	f, err := readTests(p)
	return f.Last, err
}

func RecordTest(p paths.Paths, job string, t Test) error {
	return changeTests(p, func(f *testFile) { f.Last[job] = t })
}

// TestDatabases has what earlier tests of a job left on a server.
func TestDatabases(p paths.Paths, job string) ([]TestDatabase, error) {
	f, err := readTests(p)
	return slices.DeleteFunc(f.Left, func(d TestDatabase) bool { return d.Job != job }), err
}

func AddTestDatabase(p paths.Paths, d TestDatabase) error {
	return changeTests(p, func(f *testFile) { f.Left = append(f.Left, d) })
}

func ForgetTestDatabase(p paths.Paths, d TestDatabase) error {
	return changeTests(p, func(f *testFile) {
		f.Left = slices.DeleteFunc(f.Left, func(o TestDatabase) bool { return o == d })
	})
}
