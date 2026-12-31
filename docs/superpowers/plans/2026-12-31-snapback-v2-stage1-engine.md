# Snapback v2 Stage 1: Core Engine Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `snapback` Go binary that backs up, prunes, verifies and restores MySQL, MariaDB, PostgreSQL and files to S3-compatible storage from the command line, and imports v1 settings.

**Architecture:** Small packages under `internal/`, each with one job. The `engine` package joins them and reports progress through a callback, so the stage 2 terminal UI can call the same functions as the CLI. Databases and storage are reached only through external programs (`mysqldump`, `mysql`, `pg_dump`, `psql`, `rclone`) started by one `runner` package.

**Tech Stack:** Go 1.27, `filippo.io/age`, `github.com/klauspost/compress/zstd`, `github.com/pelletier/go-toml/v2`, `github.com/spf13/cobra`, `github.com/robfig/cron/v3` (parsing only), `github.com/yeka/zip` (reading v1 ZIPs only), `golang.org/x/sys`, `golang.org/x/term`.

**Spec:** `docs/superpowers/specs/2026-12-31-snapback-v2-design.md`

## Global Constraints

- Module path `github.com/DevWizardHQ/snapback`. Work on branch `v2`. **Never change `install.sh` in this stage**: `main/install.sh` stays v1 until v2.0.0 ships.
- Linux amd64/arm64 are server targets; everything must also build and pass unit tests on macOS.
- Root install: config `/etc/snapback`, state `/var/lib/snapback`, logs `/var/log/snapback`. User install: `~/.snapback` with `state/` and `logs/` inside.
- Directories `0700`; config, secrets, state, logs and temporary files `0600` from creation.
- No secret in process arguments, logs, notifications, error text or `config show`. Pass secrets by `0600` temp file, stdin or child environment.
- Unencrypted backups are not offered.
- Never report a partial backup as success. Exit codes: `0` complete, `1` failed, `2` usage error, `3` partial.
- Retention defaults: last 3, daily 7, weekly 4, monthly 12, yearly 3.
- The newest complete backup is never pruned, and prune touches only backups with a manifest for that job.
- User-facing text is English.
- Comments follow the owner's rule: none unless a non-obvious invariant needs one, at most 2 lines.
- Tests while working: only the packages touched, `go test ./internal/<pkg> -run <Name>`. Full suite once, in Task 15.
- Commits use author `IQBAL HASAN <iqbalhasan.dev@gmail.com>`.

**Left for later stages:** Docker, MongoDB, Redis, SQLite, extra destinations, SFTP, local-folder destinations, before/after commands, restore tests, Telegram, email, terminal UI, installer, `update`, `rollback`, `uninstall`. Config uses lists for sources and destinations now, so those stages need no format change.

## Review Focus

1. **A password containing `"`, `\`, `#`, `'`, `$`, spaces or non-ASCII:** backup and restore work, and the password is not altered. (Tasks 2, 7)
2. **A process killed or a disk filled mid-run:** the next run cleans the leftovers and works; no half-written config, manifest or archive counts as good. (Tasks 2, 9, 10)
3. **A manifest whose archive was deleted by hand, or a truncated archive:** it is not a good backup and does not cause real ones to be pruned. (Task 11)
4. **A malicious or damaged archive or manifest (`../`, absolute paths, symlink then write-through):** nothing is written outside the chosen folder. (Tasks 4, 5)
5. **Database names with spaces, dashes, quotes or upper case:** they are dumped, listed and restored under the exact name. (Tasks 7, 8)

## File Structure

| Path | Responsibility |
|---|---|
| `cmd/snapback/main.go` | Signals, exit code |
| `internal/paths` | Root or user install locations |
| `internal/runner` | Start external programs, capture errors, redact |
| `internal/config` | Settings and secrets files: types, validation, safe writes |
| `internal/crypt` | `age` encryption modes and key handling |
| `internal/archive` | `tar.zst.age` writing, listing, safe extraction |
| `internal/manifest` | Manifest format and validation |
| `internal/storage` | `rclone` operations on one destination |
| `internal/retention` | Pure keep/delete decision |
| `internal/dbdump` | MySQL/MariaDB and PostgreSQL drivers |
| `internal/state` | Lock, work folder, run history |
| `internal/notify` | Slack, Discord, webhook |
| `internal/schedule` | Cron parsing and installation |
| `internal/engine` | Backup, catalog, prune, verify, restore |
| `internal/v1` | v1 config import and ZIP reading |
| `internal/cli` | Commands |
| `.github/workflows/go.yml` | Unit and integration tests |

---

### Task 1: Project skeleton, paths and runner

**Files:** Create `go.mod`, `cmd/snapback/main.go`, `internal/paths/paths.go`, `internal/runner/runner.go`, `.github/workflows/go.yml`, `.gitignore`; Test `internal/paths/paths_test.go`, `internal/runner/runner_test.go`

**Interfaces — Produces:**

```go
package paths
type Paths struct{ ConfigDir, StateDir, LogDir string; Root bool }
func Resolve(euid int, home string) Paths
func (p Paths) Config() string   // ConfigDir/config.toml
func (p Paths) Secrets() string  // ConfigDir/secrets.toml
func (p Paths) Work() string     // StateDir/work
func (p Paths) Safety() string   // StateDir/safety
func (p Paths) Ensure() error    // creates or tightens all directories to 0700

package runner
type Cmd struct{ Name string; Args []string; Env []string; Stdin io.Reader; Stdout io.Writer }
type Runner interface{ Run(ctx context.Context, c Cmd) error; Look(name string) error }
type ExitError struct{ Name string; Code int; Stderr string }  // implements error
type Redactor struct{ /* unexported */ }
func NewRedactor(secrets ...string) *Redactor
func (r *Redactor) Add(secrets ...string)
func (r *Redactor) String(s string) string
func New(r *Redactor) Runner
```

- [ ] **Step 1:** Prerequisite: `go version` prints 1.27 or later. If Go is missing, ask the owner before running `flock go install`. Create branch `v2`, then `go mod init github.com/DevWizardHQ/snapback`.
- [ ] **Step 2: Write failing tests**

```go
func TestResolve(t *testing.T) {
	root := paths.Resolve(0, "/root")
	require(t, root.Config() == "/etc/snapback/config.toml")
	require(t, root.StateDir == "/var/lib/snapback" && root.LogDir == "/var/log/snapback")
	u := paths.Resolve(501, "/home/a")
	require(t, u.Secrets() == "/home/a/.snapback/secrets.toml")
	require(t, u.StateDir == "/home/a/.snapback/state" && u.LogDir == "/home/a/.snapback/logs")
}
func TestEnsureTightensLooseDirectory(t *testing.T)    // pre-create 0755, Ensure, mode == 0700
func TestRunReturnsRedactedStderr(t *testing.T)        // sh -c 'echo "bad s3cr3t" >&2; exit 4' → ExitError{Code: 4}, Stderr "bad ***"
func TestRunCancelKillsChildGroup(t *testing.T)        // sh -c 'sleep 60 & wait', cancel after 50ms → returns in <3s, no sleep left
func TestRedactorIgnoresShortValues(t *testing.T)      // values under 4 bytes are not replaced
func TestRedactorLongestFirst(t *testing.T)            // "abcd" and "abcdef": "xabcdefx" → "x***x"
```

- [ ] **Step 3:** Run `go test ./internal/paths ./internal/runner`. Expected: build failure, undefined names.
- [ ] **Step 4:** Implement. Children run in their own process group; cancel sends SIGTERM to the group, then SIGKILL after 2 s. Keep only the last 64 KiB of stderr. `Env` is added to the parent environment. `main.go` cancels its context on SIGINT/SIGTERM.
- [ ] **Step 5:** Run the same command. Expected: PASS.
- [ ] **Step 6:** `go.yml`: on push and pull request to `main` and `v2`; `gofmt -l .` empty, `go vet ./...`, `go test -race ./...` on `ubuntu-latest` and `macos-latest`.
- [ ] **Step 7:** Commit `feat: start v2 Go module with paths and runner`.

### Task 2: Config and secrets

**Files:** Create `internal/config/{types,validate,store}.go`; Test `internal/config/{validate,store}_test.go`

**Interfaces — Produces:**

```go
package config
type Config struct {
	Version      int                    // 1
	Server       Server
	Destinations map[string]Destination
	Jobs         map[string]Job
	Notify       []Channel
	WorkDir      string                 // empty = Paths.Work()
}
type Server struct{ Name, ID, MachineID string }        // MachineID is a SHA-256, never the raw value
type Destination struct {
	Type string                          // "s3" | "rclone"
	Provider, Region, Endpoint, Bucket, Path string
	Remote string                        // existing rclone remote name, Type "rclone"
}
type Source struct {
	Name, Type string                    // Type: "mysql" | "mariadb" | "postgresql" | "files"
	Host string; Port int; Socket, User string
	Databases []string; All bool
	Paths, Exclude []string; FollowSymlinks bool
}
type Job struct {
	Enabled bool; Sources []Source; Destinations []string
	Schedule string                      // five-field cron, empty = manual only
	Encryption Encryption; Retention Retention; NotifySuccess bool
	V1Prefix string                      // set by import: BACKUP_PREFIX of old ZIPs
}
type Encryption struct{ Mode, Recipient string }         // Mode: "password" | "key"
type Retention struct{ Last, Daily, Weekly, Monthly, Yearly, KeepAllDays int; MaxSizeMB int64 }
type Channel struct{ Name, Type string }                 // "slack" | "discord" | "webhook"
type Secrets struct {
	S3        map[string]S3Keys          // by destination name
	Databases map[string]string          // "job/source" → password
	Passwords map[string][]string        // job → backup passwords, current first
	V1Zip     map[string]string          // job → v1 ZIP password
	Webhooks  map[string]string          // channel name → URL
	SafetyKey string                     // local age identity for safety backups
}
type S3Keys struct{ AccessKeyID, SecretAccessKey string }
func DefaultRetention() Retention
func (c Config) Validate() error
func (s Secrets) All() []string          // every secret value, for the Redactor
type Store struct{ /* unexported */ }
func NewStore(p paths.Paths) *Store
func (s *Store) Load() (Config, Secrets, []string, error)  // []string: warnings, e.g. tightened modes
func (s *Store) Save(Config, Secrets) error
func (s *Store) Update(fn func(*Config, *Secrets) error) error // holds a file lock
var ErrNoConfig, ErrNeedRoot error
```

- [ ] **Step 1: Write failing tests**

```go
func TestSaveCreatesPrivateFiles(t *testing.T)          // umask 0 → both files 0600, directory 0700
func TestLoadTightensLooseModeAndWarns(t *testing.T)    // chmod 0644 → Load gives one warning, mode 0600
func TestSaveIsAtomic(t *testing.T)                     // failing write leaves the old file byte-identical, no temp file left
func TestSecretRoundTrip(t *testing.T) {
	for _, pw := range []string{`a"b\c#d'e$f g`, "পাসওয়ার্ড", "line\nbreak", " lead "} { /* Save, Load, equal */ }
}
func TestDefaultRetention(t *testing.T)                 // {3,7,4,12,3,0,0}
func TestLoadMissing(t *testing.T)                      // errors.Is(err, ErrNoConfig)
func TestNonRootMeetsRootInstall(t *testing.T)          // unreadable root config → ErrNeedRoot, text contains "sudo snapback"
func TestValidate(t *testing.T)                         // table, one error naming the field each:
// job name "Shop", "../x", "a/b", "" · no sources · unknown destination · two destinations ·
// source with neither Databases nor All · duplicate source name · files source without Paths · relative path ·
// Encryption.Mode "none" · mode "key" with bad Recipient · all retention counts and KeepAllDays zero ·
// negative count · Schedule "99 * * * *"
```

- [ ] **Step 2:** Run `go test ./internal/config`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement. Job, source and destination names match `^[a-z0-9][a-z0-9-]{0,39}$`. Write to a `0600` temp file in the same directory, fsync, rename. Unknown TOML keys are errors naming the key; a `Version` above 1 is refused with "created by a newer Snapback". Exactly one destination per job in this stage.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add config and secrets store`.

### Task 3: Encryption

**Files:** Create `internal/crypt/crypt.go`; Test `internal/crypt/crypt_test.go`

**Interfaces — Produces:**

```go
package crypt
func GeneratePassword() (string, error)                 // 24 chars, groups of 6 joined by "-", no 0 O 1 l I
func GenerateKey() (private, public string, err error)  // X25519
func ValidRecipient(s string) error
func Matches(private, public string) bool
type Locker struct{ /* unexported */ }
func PasswordLocker(password string) (Locker, error)
func KeyLocker(public string) (Locker, error)
func (l Locker) Wrap(w io.Writer) (io.WriteCloser, error)
type Opener struct{ /* unexported */ }
func PasswordOpener(passwords ...string) (Opener, error) // tries each
func KeyOpener(text string) (Opener, error)              // accepts a whole key file or one line
func (o Opener) Open(r io.Reader) (io.Reader, error)
var ErrWrongKey error
```

- [ ] **Step 1: Write failing tests:** round trip in both modes; second-oldest password opens an old backup; wrong password and wrong key give `ErrWrongKey`; a truncated ciphertext returns an error before EOF; `KeyOpener` accepts `age-keygen` output including `# public key:` lines and Windows line endings; `Matches` is false for another pair; `ValidRecipient` accepts `age1…` and post-quantum `age1pq1…` keys, and an `AGE-SECRET-KEY-…` value is refused with "this is the private key, enter the public key".
- [ ] **Step 2:** Run `go test ./internal/crypt`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement with `filippo.io/age`. Generate X25519 keys because older packaged `age` versions can open them. Several scrypt identities can be passed to one `age.Decrypt` call.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add password and offline key encryption`.

### Task 4: Archive

**Files:** Create `internal/archive/{write,read,exclude}.go`; Test `internal/archive/{archive,exclude}_test.go`

**Interfaces — Consumes:** `crypt.Locker`, `crypt.Opener`. **Produces:**

```go
package archive
type Meta struct{ Databases []DBMeta }                    // stored as meta.json, first entry, encrypted
type DBMeta struct {
	Source, Name, Type, Charset, Collation, Ctype, Owner string
	Grants, Roles []string
}
type FileResult struct{ Path string; Bytes, Files int64; Warnings []string; Err error }
type Writer struct{ /* unexported */ }
func Create(path string, l crypt.Locker, m Meta) (*Writer, error)          // file mode 0600
func (w *Writer) AddDump(source, database, dumpPath string) error           // databases/<source>/<escaped name>.sql
func (w *Writer) AddPath(ctx context.Context, path string, ex Excluder, follow bool) FileResult
func (w *Writer) Close() (Sum, error)
type Sum struct{ Size int64; SHA256, MD5 string }
type Excluder struct{ /* unexported */ }
func NewExcluder(patterns []string) (Excluder, error)
func (e Excluder) Match(absPath string) bool
func ReadMeta(r io.Reader, o crypt.Opener) (Meta, error)
type Extract struct {
	Dumps map[string]string    // "source/database" → destination file
	Files []string             // original paths wanted; "/" = all
	Dir   string               // files are created below this
	Chown bool
}
func Read(ctx context.Context, r io.Reader, o crypt.Opener, e Extract) (warnings []string, err error)
```

- [ ] **Step 1: Write failing tests**

```go
func TestRoundTrip(t *testing.T)            // dump + tree with empty dir, symlink, 0640 file, name "a b'ü.txt" → same content, mode, mtime, link target
func TestDatabaseNameEscaping(t *testing.T) // `My DB/"x"` and "a.b" come back under the exact "source/database" key
func TestSelectiveFiles(t *testing.T)       // Files: {"/var/www/shop"} extracts it, not "/var/www/shop2"
func TestUnreadablePathIsError(t *testing.T)        // missing path or 0000 directory → FileResult.Err != nil
func TestVanishingAndShrinkingFileWarns(t *testing.T) // Err == nil, one warning each, archive still opens
func TestSkipsSocketsAndFifosWithWarning(t *testing.T)
func TestExtractRefusesEscape(t *testing.T) // hand-made tar: "files/../../x", "/etc/x", symlink a→/tmp then a/x: error, nothing outside Dir
func TestTruncatedArchive(t *testing.T)     // error, never nil
func TestExcluder(t *testing.T) {
	// "node_modules"    matches /a/node_modules and /a/b/node_modules, not /a/node_modules2
	// "*/vendor"        matches /a/b/vendor
	// "/var/www/cache"  matches that path and everything below it only
	// "*.log"           matches /a/b/x.log
}
```

- [ ] **Step 2:** Run `go test ./internal/archive`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement as one stream: tar → zstd → age → file, hashing the final bytes. In `*`, `/` is matched too, like v1's `tar --exclude`; a pattern without `/` matches a base name at any depth. Escape names with `url.PathEscape`. A file that shrinks is padded with zeros to its header size. Extract through `os.Root` so links cannot lead outside.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add encrypted archive format`.

### Task 5: Manifest and storage

**Files:** Create `internal/manifest/manifest.go`, `internal/storage/{storage,rclone}.go`; Test alongside each

**Interfaces — Consumes:** `runner.Runner`, `config.Destination`, `config.S3Keys`. **Produces:**

```go
package manifest
type Manifest struct {
	Format int; Snapback, ID, ServerName, ServerID, Job string     // Format 1
	Started, Finished time.Time
	Result string                                                  // "complete" | "partial"
	Archive string; Size int64; SHA256, Encryption string
	Databases []Item; Files []Item; Missing []Failure; Warnings []string
}
type Item struct{ Source, Name string; Size int64 }
type Failure struct{ Source, Name, Reason string }
func NewID(job string, t time.Time) string                         // shop_2026-12-31T020000Z_ab12cd, UTC
func Parse(b []byte) (Manifest, error)

package storage
type Object struct{ Name string; Size int64; ModTime time.Time; MD5 string }
type Store interface {
	Check(ctx context.Context) error                               // writes, reads and deletes a small test object
	Dirs(ctx context.Context, dir string) ([]string, error)
	List(ctx context.Context, dir string) ([]Object, error)        // missing directory = empty, nil
	Stat(ctx context.Context, name string) (Object, error)
	Upload(ctx context.Context, local, name string, progress func(done, total int64)) error
	Download(ctx context.Context, name, local string, progress func(done, total int64)) error
	Sync(ctx context.Context, dir, pattern, localDir string) error // fetch matching small files, remove stale local ones
	Put(ctx context.Context, name string, b []byte) error
	Delete(ctx context.Context, name string) error                 // missing object = nil
}
func Open(d config.Destination, k config.S3Keys, r runner.Runner) (Store, error)
func Dir(s config.Server, job string) string                       // "<name>-<id>/<job>"
```

- [ ] **Step 1: Write failing tests**

```go
func TestNewID(t *testing.T)            // regexp ^shop_2026-12-31T020000Z_[0-9a-f]{6}$ from 08:00+06:00
func TestParseRejects(t *testing.T)     // Format 2 · Archive "../x" · Archive != ID+".tar.zst.age" · bad job name · negative Size · unknown Result
func TestS3SecretsOnlyInEnv(t *testing.T) // fake runner: secret in Cmd.Env as RCLONE_CONFIG_SNAPBACK_SECRET_ACCESS_KEY, absent from Cmd.Args
func TestExistingRemoteUsesUserConfig(t *testing.T) // Type "rclone": args contain "myremote:bucket/path", no RCLONE_CONFIG_SNAPBACK_*
func TestListMissingDirectory(t *testing.T) // exit code 3 → empty, nil; exit code 1 → error
func TestDeleteUsesDeletefile(t *testing.T) // never "delete" or "purge"
```

- [ ] **Step 2:** Run `go test ./internal/manifest ./internal/storage`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement with `rclone copyto`, `lsjson` (`--stat --hash` for Stat), `lsf --dirs-only`, `deletefile`, `cat`, `copy --include`. For Type `s3`: `--config ""`, `RCLONE_CONFIG_SNAPBACK_TYPE=s3`, `…_NO_CHECK_BUCKET=true` for providers other than AWS, `…_ACL=private`. Progress from `--use-json-log --stats 1s` on stderr.
- [ ] **Step 4:** Run again. Expected: PASS. If `rclone` is installed, the same behaviour is tested against its local backend; skip otherwise. Commit `feat: add manifests and rclone storage`.

### Task 6: Retention

**Files:** Create `internal/retention/retention.go`; Test `internal/retention/retention_test.go`

**Interfaces — Consumes:** `config.Retention`. **Produces:**

```go
package retention
type Backup struct{ ID string; Time time.Time; Size int64; Partial, Pinned bool }
type Decision struct{ Backup Backup; Keep bool; Reasons []string }
type Plan struct{ Decisions []Decision; OverLimitBytes int64 } // newest first; >0 = still over the size limit
func Decide(b []Backup, r config.Retention, now time.Time, loc *time.Location) Plan
```

Reasons are exactly `last`, `daily`, `weekly`, `monthly`, `yearly`, `within N days`, `pinned`, `newest complete`, `recent partial`; for deletions `no rule keeps it`, `size limit`, `old partial`.

- [ ] **Step 1: Write failing tests**

```go
func TestSpecExample(t *testing.T)           // last 3, daily 7, one a day for 12 days: ids of the newest 7 kept
func TestNoBackupOnFirstOfMonth(t *testing.T) // monthly 2; backups 3 Nov, 28 Nov, 15 Dec → 28 Nov and 15 Dec kept as monthly
func TestGapsDoNotUseUpSlots(t *testing.T)   // daily 3, backups on 1, 5 and 20 March → all kept
func TestSeveralPerDay(t *testing.T)         // daily 1: newest of the day kept, the rest deleted
func TestWeekStartsMondayAcrossNewYear(t *testing.T) // 2026-12-28 and 2027-01-03 are one week; 2027-01-04 is another
func TestUsesServerTimeZone(t *testing.T)    // 2026-12-31T19:00Z is 1 January in Asia/Dhaka
func TestZeroTurnsRuleOff(t *testing.T)
func TestKeepAllDays(t *testing.T)           // 7: a backup 6d23h old kept, 7d1h old not
func TestPartialFillsNoSlot(t *testing.T)    // last 1, newest is partial: the newest complete is still kept as last
func TestPartialExpiry(t *testing.T)         // 8 days old: deleted if a newer complete exists, else kept
func TestPinnedKeptAndUsesNoSlot(t *testing.T)
func TestSizeLimit(t *testing.T)             // oldest unpinned go first; never the newest max(Last,1) complete; the rest sets OverLimitBytes
func TestNewestCompleteAlwaysKept(t *testing.T) // property test, 2000 random inputs incl. all-zero rules and future dates
```

- [ ] **Step 2:** Run `go test ./internal/retention`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement as a pure function: for each rule walk complete, unpinned backups newest first and keep one each time the period key changes, until the count is used. Period keys use `loc`; the week key is the ISO year and week. Size counts every backup given, including pinned and partial ones.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add count-based retention`.

### Task 7: MySQL and MariaDB driver

**Files:** Create `internal/dbdump/{driver,mysql}.go`; Test `internal/dbdump/mysql_test.go`, `internal/dbdump/integration_test.go`

**Interfaces — Consumes:** `runner.Runner`, `archive.DBMeta`. **Produces:**

```go
package dbdump
type Conn struct{ Type, Host string; Port int; Socket, User, Password, TempDir string }
type Driver interface {
	Tools() error                                             // names the missing program and its package
	Ping(ctx context.Context) error
	List(ctx context.Context) ([]string, error)               // no system databases
	Size(ctx context.Context, db string) (int64, error)
	Inspect(ctx context.Context, db string) (archive.DBMeta, error)
	Dump(ctx context.Context, db string, w io.Writer) error
	Exists(ctx context.Context, db string) (bool, error)
	CanCreate(ctx context.Context) (bool, error)              // may create and drop databases
	MissingRoles(ctx context.Context, m archive.DBMeta) ([]string, error)
	CreateRoles(ctx context.Context, roles []string) error    // without login
	Create(ctx context.Context, db string, m archive.DBMeta) error
	Drop(ctx context.Context, db string) error                // disconnects clients first
	Load(ctx context.Context, db string, r io.Reader) error
}
func Open(c Conn, r runner.Runner) (Driver, error)
```

- [ ] **Step 1: Write failing unit tests** (fake runner)

```go
func TestMySQLOptionFile(t *testing.T) // password `a"b\c#d` → `password="a\"b\\c#d"`; file 0600; --defaults-extra-file is Args[0]; file gone after the call, also on error
func TestMySQLPasswordNeverInArgs(t *testing.T)
func TestMySQLIdentifierQuoting(t *testing.T)   // "a`b" → "`a``b`"
func TestMySQLDumpOptions(t *testing.T)
// always: --single-transaction --quick --routines --triggers --hex-blob --default-character-set=utf8mb4
// only when `mysqldump --help` lists them: --events --set-gtid-purged=OFF --no-tablespaces --column-statistics=0
func TestMariaDBPrefersNewNames(t *testing.T)   // mariadb-dump/mariadb when present, else mysqldump/mysql
func TestListErrorIsNotEmptyList(t *testing.T)  // v1 hid this: a failed query returns an error
```

- [ ] **Step 2:** Run `go test ./internal/dbdump -run 'MySQL|MariaDB|ListError'`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement. SQL goes in on stdin, results come back with `--batch --skip-column-names`. MySQL keeps grants when a database is dropped, so `Owner`, `Grants` and `Roles` stay empty. `Drop` ends other sessions using that database first.
- [ ] **Step 4:** Run again. Expected: PASS.
- [ ] **Step 5: Integration test**, build tag `integration`, address from `SNAPBACK_TEST_MYSQL` / `SNAPBACK_TEST_MARIADB`: create `Shop-DB test` with utf8mb4 rows, a BLOB, a view, a trigger, a procedure and an event; dump; load into a new name; row checksums and object lists match. Repeat with a user whose password is `a"b\c#d'e$f g`.
- [ ] **Step 6:** Add an `integration` job to `go.yml` with `mysql:8.4` and `mariadb:11` services. Expected: PASS in CI. Commit `feat: add MySQL and MariaDB driver`.

### Task 8: PostgreSQL driver

**Files:** Create `internal/dbdump/postgres.go`; Test `internal/dbdump/postgres_test.go`, extend `integration_test.go`

**Interfaces — Consumes/Produces:** the `Driver` interface from Task 7.

- [ ] **Step 1: Write failing unit tests:** password only in `PGPASSWORD`; `psql` always has `--no-psqlrc -v ON_ERROR_STOP=1`; `pg_dump` has `--format=plain --no-password`; identifier `a"b` becomes `"a""b"`; `List` skips templates and includes `postgres` only if it holds user tables; `pg_dump` older than the server gives "server is PostgreSQL 17 but pg_dump is 14; install postgresql-client-17".
- [ ] **Step 2:** Run `go test ./internal/dbdump -run Postgres`. Expected: FAIL.
- [ ] **Step 3:** Implement. Connect to `postgres` for server-level work. `Inspect` records encoding, collation, ctype, owner, database grants, and in `Roles` every role that owns or is granted something in the database. `Create` uses `TEMPLATE template0` with those values, then applies owner and grants. `Drop` uses `WITH (FORCE)`, or `pg_terminate_backend` first before version 13.
- [ ] **Step 4:** Run again. Expected: PASS.
- [ ] **Step 5: Integration** (`SNAPBACK_TEST_POSTGRES`): the Task 7 round trip with a sequence, a function, a view, a non-default owner and a grant; load on a server without that role: `MissingRoles` names it, and after `CreateRoles` the load succeeds; drop while another session is connected succeeds. Add `postgres:17` to CI with the matching client.
- [ ] **Step 6:** Commit `feat: add PostgreSQL driver`.

### Task 9: Lock, history, notifications, schedule

**Files:** Create `internal/state/state.go`, `internal/notify/notify.go`, `internal/schedule/schedule.go`; Test alongside each

**Interfaces — Consumes:** `paths.Paths`, `config` types, `runner.Runner`. **Produces:**

```go
package state
type Run struct{ Job, ID, Result, Error string; Started, Finished time.Time; Size int64; Missing []manifest.Failure }
func Lock(ctx context.Context, p paths.Paths, waiting func()) (unlock func(), err error) // one run per server, waits its turn
func NewWork(dir string) (path string, cleanup func(), err error) // call under Lock; first removes leftovers of dead runs
func Record(p paths.Paths, r Run) error
func Last(p paths.Paths, job string, n int) ([]Run, error)        // newest first
func FreeBytes(path string) (int64, error)

package notify
type Event struct{ Server, Job, Result, Message string; Time time.Time } // Result: complete | partial | failed | warning
func Send(ctx context.Context, ch []config.Channel, urls map[string]string, e Event) error

package schedule
func Parse(spec string) (cron.Schedule, error)
func Overdue(spec string, lastSuccess, now time.Time) bool        // 1 hour of grace
func Install(ctx context.Context, p paths.Paths, jobs map[string]config.Job, binary string, r runner.Runner) error
```

- [ ] **Step 1: Write failing tests**

```go
func TestLockWaitsThenRuns(t *testing.T)            // second Lock calls waiting() once, gets the lock after unlock
func TestLockReleasedWhenProcessDies(t *testing.T)  // helper process killed with SIGKILL → Lock succeeds
func TestNewWorkRemovesLeftovers(t *testing.T)      // only its own run-* directories; other files in a custom WorkDir stay
func TestHistorySurvivesTornLine(t *testing.T)      // half a JSON line at the end is skipped
func TestPayloads(t *testing.T)                     // slack {"text":…}, discord {"content":…}, webhook {status,message,hostname,timestamp,tool,job}
func TestSendErrorHidesURL(t *testing.T)            // error names the channel, not its URL
func TestCronDFile(t *testing.T)
// line `0 2 * * * root /usr/local/bin/snapback backup shop --scheduled`; has PATH= and HOME=/root;
// disabled jobs and jobs without a schedule are left out
func TestUserCrontabKeepsOtherLines(t *testing.T)   // text outside "# BEGIN SNAPBACK" … "# END SNAPBACK" is byte-identical
func TestCrontabReadFailureStops(t *testing.T)      // read error other than "no crontab" → nothing is written
```

- [ ] **Step 2:** Run `go test ./internal/state ./internal/notify ./internal/schedule`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement. Lock with `flock` on `StateDir/lock`. History is JSON lines in `StateDir/history.jsonl`, trimmed to the newest 1000. Root on Linux writes `/etc/cron.d/snapback` (`0644`, no secrets); anyone else uses the marked crontab block. Notifications time out after 10 s and never change a run's result.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add run state, notifications and scheduling`.

### Task 10: Backup engine

**Files:** Create `internal/engine/{engine,backup,identity}.go`; Test `internal/engine/{backup,identity}_test.go`, `internal/engine/fakes_test.go`

**Interfaces — Consumes:** everything above. **Produces:**

```go
package engine
type Engine struct {
	Paths paths.Paths; Store *config.Store; Runner runner.Runner; Redactor *runner.Redactor
	Now func() time.Time
	OpenDB      func(dbdump.Conn) (dbdump.Driver, error)
	OpenStorage func(config.Destination, config.S3Keys) (storage.Store, error)
	Progress func(Step)                                  // may be nil
}
type Step struct{ Phase, Item string; Done, Total int64 } // Phase: check dump archive upload verify prune load
func New(p paths.Paths) (*Engine, error)
func (e *Engine) Backup(ctx context.Context, job string, o BackupOptions) (manifest.Manifest, error)
type BackupOptions struct{ Scheduled bool; Only string }  // Only: "" | "db" | "files"
func (e *Engine) TestJob(ctx context.Context, job string) []Check
type Check struct{ Name string; Err error }
var ErrPartial error                                      // returned together with a valid manifest
func SetupIdentity(c *config.Config, name string) error
func (e *Engine) IdentityChanged(c config.Config) bool
```

- [ ] **Step 1: Write failing tests** (in-memory fakes for `Driver` and `storage.Store`)

```go
func TestBackupHappyPath(t *testing.T)            // archive uploaded before manifest; complete; work folder empty afterwards; history has it
func TestOneOfTenDatabasesFails(t *testing.T)     // 9 items, 1 Missing, Result partial, ErrPartial, notified, prune not called
func TestEverythingFails(t *testing.T)            // nothing uploaded, history "failed", notified
func TestMissingFilePathIsPartial(t *testing.T)
func TestAllDatabasesFindsNone(t *testing.T)      // All: true and an empty list → failed, not an empty success
func TestUploadSizeOrMD5Mismatch(t *testing.T)    // failed, no manifest, uploaded object deleted
func TestManifestUploadFails(t *testing.T)        // failed; the archive counts as incomplete
func TestCancelCleansUp(t *testing.T)             // work folder empty, no manifest, history "failed"
func TestNotEnoughDisk(t *testing.T)              // stops before dumping; message has needed and free bytes and the folder
func TestDisabledJob(t *testing.T)                // refused, says how to enable it
func TestPruneFailureKeepsBackupComplete(t *testing.T) // backup nil error, warning notified
func TestIdentityChangedSkipsPrune(t *testing.T)  // backup still runs, warning says `snapback server`
func TestErrorsAreRedacted(t *testing.T)          // DB password in a driver error is absent from history, log and notification
```

- [ ] **Step 2:** Run `go test ./internal/engine`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement the order: lock → work folder → tools → connections → disk → dump each → archive → upload → verify → manifest → history → prune → notify. Needed disk is the sum of database sizes plus selected file sizes. Verify compares size, and MD5 when storage returns one. Dump files are deleted once archived. `SetupIdentity` adds 6 random hex characters as ID; the machine value is `/etc/machine-id` on Linux and `IOPlatformUUID` on macOS, hashed.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add backup engine`.

### Task 11: Catalog, prune, pin, verify

**Files:** Create `internal/engine/{catalog,prune,verify}.go`; Test alongside

**Interfaces — Consumes:** Tasks 5, 6, 10. **Produces:**

```go
type Location struct{ Destination, Server, Job string }   // Server "" = this server; else "<name>-<id>"
type Entry struct{ manifest.Manifest; Pinned bool; Broken string } // Broken: "archive missing", "archive size differs"
type Catalog struct{ Entries []Entry; Incomplete, V1 []storage.Object } // newest first
func (e *Engine) List(ctx context.Context, l Location) (Catalog, error)
func (e *Engine) Browse(ctx context.Context, destination string) ([]Location, error)
func (e *Engine) PlanPrune(ctx context.Context, job string, r *config.Retention) (retention.Plan, error) // r nil = saved rules
func (e *Engine) Prune(ctx context.Context, job string, p retention.Plan) (deleted int, err error)
func (e *Engine) Pin(ctx context.Context, job, id string, on bool) error
func (e *Engine) Verify(ctx context.Context, l Location, id string) error
func (e *Engine) DeleteV1(ctx context.Context, job string, names []string) error
```

- [ ] **Step 1: Write failing tests**

```go
func TestMissingOrTruncatedArchiveIsNotGood(t *testing.T) // manifest without archive, or wrong size: Broken, not given to retention, older good backup kept
func TestArchiveWithoutManifest(t *testing.T)     // in Incomplete, never deleted by Prune
func TestForeignFilesUntouched(t *testing.T)      // "notes.txt", v1 ZIP and another job's manifest copied in: never deleted
func TestBadManifestIsReportedNotFatal(t *testing.T)
func TestPruneDeletesArchiveThenManifest(t *testing.T) // order; stopping between leaves a Broken entry that the next prune removes
func TestPruneRechecksUnderLock(t *testing.T)     // a backup pinned after PlanPrune is not deleted
func TestPinIsMarkerObject(t *testing.T)          // <id>.pin; the manifest is not rewritten
func TestVerifyDetectsChangedByte(t *testing.T)
func TestDeleteV1OnlyAcceptsV1Names(t *testing.T) // refuses anything not listed in Catalog.V1
func TestBrowseOtherServers(t *testing.T)         // finds servers and jobs from folder names, checked against a manifest
```

- [ ] **Step 2:** Run `go test ./internal/engine -run 'Archive|Manifest|Prune|Pin|Verify|V1|Browse|Foreign'`. Expected: FAIL.
- [ ] **Step 3:** Implement. Manifests are cached with `Store.Sync` under `StateDir/cache`. `V1` lists objects in the destination's own path matching `^<V1Prefix>_((db|files)_)?\d{4}-\d{2}-\d{2}_\d{6}\.zip$`. Connect Task 10's prune step to `PlanPrune` and `Prune`.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add backup catalog, prune and verify`.

### Task 12: Restore engine

**Files:** Create `internal/engine/{restore,safety}.go`; Test `internal/engine/restore_test.go`

**Interfaces — Consumes:** Tasks 4, 7, 8, 11. **Produces:**

```go
type RestoreRequest struct {
	Location Location; ID string                  // ID "latest" = newest complete
	LocalFile string                              // instead of Location and ID
	Opener *crypt.Opener                          // nil = saved passwords of the job
	Databases []DBTarget; Files []string
	Dir string; InPlace bool                      // files: exactly one of the two
	NoSafety, CreateRoles bool
}
type DBTarget struct{ Source, Database, As string; Overwrite bool; Conn *dbdump.Conn } // Conn nil = job's own
type RestoreResult struct{ Databases []DBResult; Files int64; Warnings []string }
type DBResult struct{ Target DBTarget; Err error; SafetyFile string; RolledBack bool; RollbackErr error }
type NeedAdminError struct{ Source string }
type MissingRolesError struct{ Roles []string }
var ErrNeedKey, ErrExists error
func (e *Engine) Restore(ctx context.Context, r RestoreRequest) (RestoreResult, error)
```

- [ ] **Step 1: Write failing tests**

```go
func TestNewDatabaseRefusesExistingName(t *testing.T) // ErrExists, Drop never called
func TestNothingChangesBeforeArchiveIsProven(t *testing.T) // wrong SHA-256, wrong key, truncated or missing dump: no Create, Drop or Load
func TestOverwriteOrder(t *testing.T)            // extract, safety dump, Drop, Create, Load
func TestLoadFailureRollsBack(t *testing.T)      // RolledBack true, old data back, both errors reported
func TestRollbackFailureKeepsSafetyFile(t *testing.T) // SafetyFile exists, its path is in the message
func TestCancelDuringLoadStillRollsBack(t *testing.T) // rollback uses its own context
func TestSafetyWorksForKeyJobs(t *testing.T)     // opened with Secrets.SafetyKey, not the job's key
func TestRestoreFromSafetyFile(t *testing.T)     // LocalFile inside Paths.Safety() opens with SafetyKey, no key asked
func TestSafetyDiskShort(t *testing.T)           // stops before Drop; NoSafety continues
func TestSafetyExpiry(t *testing.T)              // 7 days; only files Snapback created
func TestNeedAdmin(t *testing.T)                 // CanCreate false → NeedAdminError before any change; admin Conn is not saved
func TestMissingRoles(t *testing.T)              // MissingRolesError; with CreateRoles it continues
func TestSeveralDatabasesOneFails(t *testing.T)  // others finish; overall error names the failed one
func TestKeyJobWithoutKey(t *testing.T)          // ErrNeedKey
func TestLatestSkipsPartial(t *testing.T)
func TestLocalFileWithoutJob(t *testing.T)       // contents from ReadMeta; needs Opener and Conn
func TestFilesDoNotRemoveExtraFiles(t *testing.T)
```

- [ ] **Step 2:** Run `go test ./internal/engine -run 'Restore|Safety|Overwrite|Roll|Need|Latest|Local|Files|Several|Key|Nothing|NewDatabase|MissingRoles|Cancel'`. Expected: FAIL.
- [ ] **Step 3:** Implement. Download, check SHA-256, then extract the needed dumps into the work folder, all before touching a database. Safety backups use the archive format with a key made on first use and kept in `Secrets.SafetyKey`. Files are owned by their stored IDs only when running as root.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add restore engine with safety backups`.

### Task 13: v1 import and v1 ZIP restore

**Files:** Create `internal/v1/{import,zip}.go`, `internal/v1/testdata/{full.zip,db.zip,config.conf}`; Modify `internal/engine/restore.go`; Test `internal/v1/v1_test.go`

**Interfaces — Consumes:** `config`, `archive.Extract`. **Produces:**

```go
package v1
type Found struct{ ConfigPath, CronLine, Schedule string; User bool }
func Detect(p paths.Paths, r runner.Runner) (*Found, error)              // nil when there is no v1
func Import(ctx context.Context, path string, r runner.Runner) (Imported, error)
type Imported struct{ Destination config.Destination; Job config.Job; Secrets config.Secrets; NeedsPassword bool; Warnings []string }
func List(zipPath string) (databases []string, files bool, err error)
func ReadZip(ctx context.Context, zipPath, password string, e archive.Extract) error
func RemoveCronLine(ctx context.Context, f Found, r runner.Runner) error
```

- [ ] **Step 1:** Build fixtures with v1's own commands (`zip -q -r -P 'testpass123' full.zip .` over `Databases/` and `Files/files.tar`), once compressed and once from an empty password.
- [ ] **Step 2: Write failing tests**

```go
func TestImportMapsEverything(t *testing.T)
// DB_MULTIPLE "*" → All; "db1, db2" → both; else DB_NAME. RCLONE_REMOTE → Destination{Type: "rclone"}
// KEEP_ALL 7 → KeepAllDays 7; DAILY 16, WEEKLY 8, MONTHLY 4, YEARLY 2; Last 3; EXCEEDS_MB 5000 → MaxSizeMB 5000
// ZIP_PASSWORD → Passwords and V1Zip; WEBHOOK_URL → channel typed by its host; BACKUP_PREFIX → V1Prefix
// BACKUP_FILES false → no files source; DB_DRIVER "none" or BACKUP_DATABASE false → no database source
func TestImportPasswordCharacters(t *testing.T)       // '…$x"y\z…' arrives unchanged
func TestImportWithoutZipPassword(t *testing.T)       // NeedsPassword true
func TestImportRefusesUnsafeOwner(t *testing.T)       // file writable by others, or owned by neither root nor the user: refused, not run
func TestImportRefusesPlaceholders(t *testing.T)      // "your_password", "your-bucket-name", "change-this-password" name the field
func TestImportWarnsToChangePasswords(t *testing.T)
func TestReadZipEncrypted(t *testing.T)               // database and file content equal to the source
func TestReadZipWrongPassword(t *testing.T)
func TestRemoveCronLineOnlyV1(t *testing.T)           // removes "snapback backup >>" line, keeps an unrelated line mentioning snapback
```

- [ ] **Step 3:** Run `go test ./internal/v1`. Expected: FAIL, undefined.
- [ ] **Step 4:** Implement. The v1 file is bash, so read it as v1 did: `bash` sources it in an empty environment and prints the known variables separated by NUL. `ReadZip` uses `github.com/yeka/zip`; if a fixture fails with it, stop and report rather than passing the password to `unzip -P`. In `Restore`, a `LocalFile` or ID ending `.zip` goes through `ReadZip` and has no metadata, so new databases get server defaults.
- [ ] **Step 5:** Run again, plus `go test ./internal/engine -run V1Zip` for a v1 restore through the engine. Expected: PASS. Commit `feat: import v1 settings and restore v1 backups`.

### Task 14: Commands

**Files:** Create `internal/cli/{root,backup,restore,job,config,misc,prompt}.go`; Modify `cmd/snapback/main.go`; Test `internal/cli/cli_test.go`

**Interfaces — Produces:** `func Run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int`

| Command | Notes |
|---|---|
| `backup [job] [--all] [--only db\|files] [--scheduled]` | One job may be omitted when only one exists |
| `list [job] [--destination D] [--server S] [--all-servers] [--json]` | Shows pinned, partial, broken, incomplete, v1 |
| `download <job> <id> [dir]`, `verify <job> <id>`, `pin` / `unpin <job> <id>` | |
| `prune <job> [--dry-run] [--yes]`, `prune <job> --v1 <name>…` | Table: action, time, size, reasons |
| `restore <job> [--backup ID] [--db NAME[:NEW]]… [--overwrite] [--files PATH]… [--to DIR \| --in-place] [--file F] [--server S --destination D] [--key-file F \| --password-file F] [--admin-user U] [--create-roles] [--no-safety] [--yes]` | Prompts for a missing key, password or admin password |
| `job list\|add\|edit\|remove\|enable\|disable` | `add` and `edit` take flags; `remove` never deletes backups |
| `destination list\|add\|remove`, `notify list\|add\|remove`, `test [job]` | `add` tests before saving |
| `server show\|init\|new-identity\|keep-identity\|adopt <name-id>` | `adopt` asks that the old server is gone |
| `config show\|export\|import`, `import-v1 [--config F] [--activate]`, `schedule apply`, `logs`, `version` | |
| `backup-db`, `backup-files`, `cleanup`, `configure`, `cron [schedule]` | v1 names: map to the new command and say so once on stderr |

- [ ] **Step 1: Write failing tests**

```go
func TestExitCodes(t *testing.T)               // complete 0, failed 1, bad flag 2, partial 3
func TestHelpAndVersionWithoutConfig(t *testing.T) // also `job add`, `import-v1`, `config import`: none fail for lack of a config
func TestNoSecretFlags(t *testing.T)           // walks every command: no flag takes a password, secret or key value directly
func TestPasswordJobNeedsProof(t *testing.T)   // generated password shown once; job stays disabled until typed back
func TestKeyJobNeedsProof(t *testing.T)        // private key shown once, never saved; pasting the public key is refused
func TestPasswordChangeKeepsOld(t *testing.T)  // Passwords[job] == {new, old}
func TestOverwriteNeedsTypedName(t *testing.T) // wrong name cancels with exit 1; --yes needs --overwrite as well
func TestNonInteractiveNeverHangs(t *testing.T) // no terminal and no --yes: exit 2 with the flag to use
func TestConfigShowHidesSecrets(t *testing.T)
func TestExportImport(t *testing.T)            // without secrets by default; --with-secrets writes an age password file, 0600
func TestImportV1Activate(t *testing.T)        // test fails → v1 cron line still there, job disabled; passes → swapped, old config copied 0600
func TestImportV1NeedsPasswordNoTerminal(t *testing.T) // stops, v1 untouched
func TestListJSON(t *testing.T)                // valid JSON on stdout, nothing else
```

- [ ] **Step 2:** Run `go test ./internal/cli`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement with cobra; no logic beyond parsing, prompting and printing. Secrets come from a hidden prompt, `--password-file`, `--key-file` or `--…-stdin`. A supplied public key or password file counts as already saved. Output goes to the terminal and, redacted, to `LogDir/snapback.log`, rotated at 10 MB with 5 kept. With no arguments print help until stage 2.
- [ ] **Step 4:** Run again. Expected: PASS. Commit `feat: add snapback commands`.

### Task 15: End-to-end proof

**Files:** Create `test/e2e/e2e_test.go` (build tag `integration`); Modify `.github/workflows/go.yml`; Create `docs/v2-stage1-usage.md`

- [ ] **Step 1: Write the tests** against the built binary, with MySQL 8.4, MariaDB 11, PostgreSQL 17 and MinIO in CI. Each database runs as its own parallel CI job.

```go
func TestFullCycle(t *testing.T)      // password and key mode: backup, list, restore into a new name, restore over the existing one, files; data equal
func TestLostServer(t *testing.T)     // new empty home: destination add, list --all-servers, restore with only the password or key
func TestOpensWithAgeTool(t *testing.T) // `age -d | zstd -d | tar -t` lists databases/ and files/
func TestPruneOnRealStorage(t *testing.T)
func TestV1Upgrade(t *testing.T)      // install v1 from install.sh, back up, import-v1 --activate, back up, restore the v1 ZIP
func TestNoSecretLeaks(t *testing.T)  // during backup and restore poll /proc/*/cmdline; then search logs, stdout, stderr, history and manifests for each secret
func TestKillDuringBackup(t *testing.T) // SIGKILL mid-dump; next backup is complete and the work folder is empty
```

- [ ] **Step 2:** Push the branch only with the owner's go-ahead. Expected: every CI job PASS, and the existing v1 workflow still passes.
- [ ] **Step 3:** `docs/v2-stage1-usage.md`: the shortest path from `server init` to the first restore, marked as pre-release.
- [ ] **Step 4:** Run the whole suite once locally: `go vet ./... && go test -race ./...`. Expected: PASS; report any failure by name.
- [ ] **Step 5:** Commit `test: prove the v2 engine end to end`.
