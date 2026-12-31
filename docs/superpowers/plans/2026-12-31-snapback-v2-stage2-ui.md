# Snapback v2 Stage 2: Terminal UI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `snapback` without arguments opens a terminal UI in which a person can do everything stage 1 offers as commands: set up, back up, look at backups, prune, restore, and change settings.

**Architecture:** The rules that now live in `internal/cli` (save a job, prove a password, test a destination, take over v1) move to a new package `internal/manage`, which neither prints nor asks. The commands and the UI both call it, so they cannot behave differently. `internal/ui` is a Bubble Tea program: one root model holding a stack of screens, and one task runner that allows a single engine operation at a time.

**Tech Stack:** Added to stage 1: `charm.land/bubbletea/v2` v2.4.2, `charm.land/bubbles/v2` v2.2.2, `charm.land/lipgloss/v2` v2.1.2, `charm.land/huh/v2` v2.0.3 (forms), `github.com/charmbracelet/x/ansi` (width and escape handling). Tests only: `github.com/creack/pty`. The four `charm.land` versions were checked together on 2026-12-31: an embedded form, paste, a hidden password and a 40-item list work.

**Spec:** `docs/superpowers/specs/2026-12-31-snapback-v2-design.md`, sections *Terminal UI*, *Secrets*, *Encryption*, *Memory*, *Retention*, *Restore*.

## Global Constraints

- Branch `v2`. **Never change `install.sh` or `main`.** Commit author `IQBAL HASAN <iqbalhasan.dev@gmail.com>`.
- Every command keeps its present behaviour, output and exit code. The tests in `internal/cli` may change only in how they reach the fakes (Task 1).
- `snapback` with no arguments opens the UI only when standard input and output are terminals and `TERM` is not `dumb`. Otherwise it prints help and exits 0, as now.
- No operation exists only in the UI.
- Usable at 80×24: no screen may be wider or taller. Below 60×15 the UI shows only `Make this window larger (at least 60×15)`.
- Everything works by keyboard. Status always has a symbol or word as well as a colour. Colours are the terminal's own 16; `NO_COLOR` is respected.
- UI text is English.
- No secret on screen except a new password or private key, once, on the screen made for it. None in logs, errors or process arguments. Typed secrets are hidden.
- One engine operation at a time, and so at most one `rclone`.
- Memory: the UI holds one job's catalog at a time and at most 200 log lines. Idle under 40 MB; `TestMemoryStaysLow` keeps its 120 MB limit.
- Closing the UI, `SIGHUP` (a dropped SSH connection) and `SIGTERM` stop a running operation cleanly: work folder removed, run recorded as failed, failure notified.
- Comments: none unless a non-obvious invariant needs one, at most 2 lines.
- Tests while working: only the packages touched. Full suite once, in Task 13.

**Left for later stages:** the update screen and the `u` key, installing missing tools during setup (stage 3); Docker, MongoDB, Redis, SQLite (stage 4); extra destinations, before/after commands, restore tests, Telegram, email (stage 5). No placeholder is shown for them.

## Review Focus

1. **The SSH connection drops during a backup or restore:** the operation ends cleanly and the next run works; a database being replaced is rolled back. (Tasks 4, 6, 13)
2. **A name from storage or a database server holds terminal escape codes or new lines:** it is shown harmlessly and cannot repaint the screen or hide a warning. (Task 4)
3. **The user leaves the screen that shows a new password or key without typing it back:** the job stays disabled, says why, and offers a way forward. (Task 8)
4. **Storage is slow or unreachable:** the dashboard opens at once with what is known locally, keys keep working, and the error is shown beside the job it belongs to. (Task 5)
5. **A scheduled job whose cron line never fires:** it becomes *overdue* on the dashboard, also when it has never run. (Task 3)

## How it looks

```
 Snapback 2.0 ─────────────────────────────────────────────── web-1-a1b2c3
   JOB            LAST BACKUP              NEXT            KEPT
 ▸ shop           ✓ today 02:00   1.2 GB   tomorrow 02:00  18
   client-a       ✗ failed 03:00           tomorrow 03:00  11
   www            ! overdue, 3 days ago    today 04:00     7
   old            – disabled               –               4

   client-a: could not connect to the database server at localhost

 enter Open  b Backup  r Restore  p Prune  n New  s Settings  l Logs  q Quit
```

```
 shop › Backup ─────────────────────────────────────────────── web-1-a1b2c3
   ✓ check
   ✓ dump      shop, blog
   ▸ upload    shop_2026-12-31T020000Z_a1b2c3.tar.zst.age
               ██████████████░░░░░░░░░░  58%   702 MB of 1.2 GB   01:42

 esc Stop
```

```
 New job › Save this password ──────────────────────────────── web-1-a1b2c3
   Backup password of job shop:

 k7Qm2x-Vb9TnR-hW4cZp-Ls8dYf

   Save it now, away from this server. If the server is lost, you need it
   to open the backups.

   Type it back from where you saved it
   > ****

 enter Check  esc Finish later (the job stays disabled)
```

## File Structure

| Path | Responsibility |
|---|---|
| `internal/testkit` | Fakes shared by the tests of `cli`, `manage` and `ui`; never imported by the program |
| `internal/manage` | Rules for changing settings, status overview, unlocking, v1 takeover; no printing, no questions |
| `internal/cli` | Flags, prompts and printing around `manage` |
| `internal/engine` | Gains `Pruner` and `Contents` |
| `internal/ui/ui.go` | Program start and stop, root model, screen stack, frame |
| `internal/ui/tasks.go` | One engine operation at a time, progress, cancellation |
| `internal/ui/style.go` | Colours, symbols, text cleaning and cutting |
| `internal/ui/form.go` | One wrapper around `huh` for all forms, confirm and typed-name questions |
| `internal/ui/table.go` | Selectable, scrolling list used by every list screen |
| `internal/ui/{dashboard,run,job,jobform,secret,prune,restore,settings,setup,logs}.go` | One screen or flow each |
| `test/e2e/ui_test.go` | The real program in a pseudo-terminal |

---

### Task 1: Shared test fakes and the `manage` package, part 1

**Files:**
- Create: `internal/testkit/testkit.go`, `internal/manage/manage.go`, `internal/manage/log.go`, `internal/manage/settings.go`, `internal/manage/settings_test.go`
- Modify: `internal/cli/root.go`, `internal/cli/config.go`, `internal/cli/cli_test.go`

**Interfaces:**
- Produces, `testkit` (moved from `cli_test.go`, exported): `DirStore`, `FakeDB{Data map[string]string; Fail map[string]error}`, `FakeRunner{Crontab string}`, and
  `type World struct { Home, Bucket, Files string; DB *FakeDB; Run *FakeRunner; Storage error }`, `func New(t *testing.T) *World`, `func (w *World) Engine() (*engine.Engine, error)`, `func (w *World) Settings() (config.Config, config.Secrets)`
- Produces, `manage`:

```go
type Manager struct {
	Eng    *engine.Engine
	Log    *Log
	Binary string // for the cron line
}
func New(eng *engine.Engine) (*Manager, error)
func (m *Manager) Settings() (c config.Config, s config.Secrets, warnings []string, err error) // adds secrets to the redactor
func (m *Manager) ApplySchedule(ctx context.Context) error
func (m *Manager) SaveDestination(ctx context.Context, name string, d config.Destination, k config.S3Keys) error // tests it first
func (m *Manager) RemoveDestination(name string) error
func (m *Manager) SaveChannel(ctx context.Context, ch config.Channel, address string) error // sends a test message first
func (m *Manager) RemoveChannel(name string) error
func (l *Log) Write(line string)               // cli's logFile, unchanged rules
func (l *Log) Tail(n int) ([]string, error)    // reads at most the last 256 KB
```

- [ ] **Step 1: Move the fakes** to `testkit`, let `cli_test.go` use them, change no assertion. Run `go test ./internal/cli`. Expected: PASS. Check that the program does not contain them: `go list -deps ./cmd/snapback | grep testkit` prints nothing.
- [ ] **Step 2: Write the failing tests** in `settings_test.go`:

```go
func TestDestinationIsTestedBeforeSaving(t *testing.T)
	// w.Storage = errors.New("no access"): SaveDestination returns an error containing "was not saved"; Settings has no destination
	// then w.Storage = nil: saved, and S3 keys are in the secrets
func TestSwitchToRemoteForgetsKeys(t *testing.T)     // s3 → rclone under the same name: no entry in Secrets.S3
func TestUsedDestinationStays(t *testing.T)          // RemoveDestination: error contains "is used by job shop"
func TestChannelIsTestedBeforeSaving(t *testing.T)   // httptest server answering 500: nothing saved; 200: saved, address only in Secrets.Webhooks
func TestLogTail(t *testing.T)                       // 1 MB log: Tail(200) returns the last 200 lines, first one whole; no file: empty, nil
```

- [ ] **Step 3:** Run `go test ./internal/manage`. Expected: FAIL, `undefined: New`.
- [ ] **Step 4:** Implement by moving the bodies out of `destinationAdd`, `destinationCmd`, `notifyCmd`, `settings`, `applySchedule`, `logFile` and `logsCmd`. The commands keep flags, questions (such as "exists with another bucket. Replace it?") and printing.
- [ ] **Step 5:** Run `go test ./internal/manage ./internal/cli`. Expected: PASS.
- [ ] **Step 6:** Commit `refactor: move settings rules out of the command line`.

### Task 2: `manage`, part 2: jobs, proof, identity, v1, settings files

**Files:**
- Create: `internal/manage/jobs.go`, `internal/manage/transfer.go`, `internal/manage/jobs_test.go`
- Modify: `internal/cli/job.go`, `internal/cli/prompt.go`, `internal/cli/restore.go`, `internal/cli/config.go`

**Interfaces:**
- Consumes: Task 1.
- Produces:

```go
var ErrNotProven = errors.New("the password or key was not typed back")

type JobChange struct {
	Job            config.Job
	DBPasswords    map[string]string // by source name; "" is "no password"
	BackupPassword string            // new one, or empty
	Unproven       bool              // the password or key was generated and not typed back yet
}
func (m *Manager) SaveJob(ctx context.Context, name string, ch JobChange, isNew bool) error
func (m *Manager) EnableJob(ctx context.Context, name, proof string) error // proof may be empty when Encryption.Saved
func (m *Manager) DisableJob(ctx context.Context, name string) error
func (m *Manager) RemoveJob(ctx context.Context, name string) error
func WrongPassword(want, got string) string // "" when right, else the reason to show
func WrongKey(public, got string) string
func (m *Manager) Databases(ctx context.Context, c dbdump.Conn) ([]string, error) // Tools, Ping, List; 30 s limit

func Unlock(text string) (crypt.Opener, error) // private key or password
func HostName() string
func (m *Manager) SetServer(f func(*config.Config) error) (folder string, err error)

type V1 struct { Found v1.Found; Imported v1.Imported; NeedsPassword bool }
func (m *Manager) FindV1(ctx context.Context, file string) (*V1, error) // nil when there is none
func (m *Manager) SaveV1(ctx context.Context, in *V1, password string) error
func (m *Manager) ActivateV1(ctx context.Context, f v1.Found) (oldConfig string, err error)

func (m *Manager) Export(file, password string) error // empty password: without secrets
func (m *Manager) ReadExport(file, password string) (*Bundle, error) // ErrLocked when it needs a password
func (m *Manager) Load(ctx context.Context, b *Bundle) error
```

`SaveJob` keeps stage 1's order for a new unproven job: written first, disabled, so a password that was shown is never lost. An existing job with `Unproven` returns `ErrNotProven` and is not touched. The UI therefore proves first, then saves, when it edits.

- [ ] **Step 1: Write the failing tests** in `jobs_test.go`:

```go
func TestUnprovenNewJobIsDisabled(t *testing.T)      // SaveJob: Enabled false, Saved false, password stored, no cron line
func TestUnprovenChangeIsRefused(t *testing.T)       // errors.Is(err, ErrNotProven); old password still first
func TestEnableNeedsRightProof(t *testing.T)         // "wrong" → error "That is not the password."; right one → enabled, cron line written
func TestEnableWithPublicKeyAsProof(t *testing.T)    // error contains "That is the public key"
func TestPlainEditKeepsProofState(t *testing.T)      // unproven job, change only retention: Saved stays false
func TestRemovedSourceForgetsPassword(t *testing.T)  // Secrets.Databases has no "shop/db"
func TestDatabasesNamesTheProblem(t *testing.T)      // missing tool, failed ping: that error, password not in it
```

- [ ] **Step 2:** Run `go test ./internal/manage -run 'Unproven|Enable|Edit|Removed|Databases'`. Expected: FAIL, `undefined: JobChange`.
- [ ] **Step 3:** Implement by moving the bodies of `saveJob`, `jobEnable`, `jobRemove`, `wrongPassword`, `wrongKey`, `unlockWith`, `importV1`, `takeOver`, `saveV1`, `activateV1`, `configExport`, `configImport`, `hostName`, `serverCmd.change`.
- [ ] **Step 4:** Run `go test ./internal/manage ./internal/cli`. Expected: PASS, with no assertion in `internal/cli` changed.
- [ ] **Step 5:** Commit `refactor: share job, v1 and settings-file rules with the coming UI`.

### Task 3: Status overview, instant prune preview, contents of a file

**Files:**
- Create: `internal/manage/overview.go`, `internal/manage/overview_test.go`
- Modify: `internal/config/types.go`, `internal/engine/prune.go`, `internal/engine/restore.go`, `internal/cli/job.go`, their tests

**Interfaces:**
- Produces:

```go
// config.Job gains:
Since time.Time `toml:"since,omitempty"` // when it was last enabled or its schedule changed

type Status struct {
	Name    string
	Job     config.Job
	Last    *state.Run // newest run, nil when it never ran
	Good    *state.Run // newest complete one
	Next    time.Time  // zero without a schedule or when disabled
	Overdue bool
}
func (m *Manager) Overview(now time.Time) ([]Status, error) // local files only, sorted by name

// Pruner lists the backups once, so rules can be tried without asking storage again.
func (e *Engine) Pruner(ctx context.Context, job string) (*Pruner, error)
func (p *Pruner) Rules() config.Retention
func (p *Pruner) Plan(r config.Retention) (retention.Plan, error)

// Contents opens a local backup file. Only databases are known in advance; files are chosen by path.
func (e *Engine) Contents(ctx context.Context, r RestoreRequest) (archive.Meta, error)
```

Overdue: enabled, has a schedule, and `schedule.Overdue(j.Schedule, latest(Good.Started, j.Since), now)`. A job from stage 1 has no `Since`; without any good run its oldest known run is used, and without any run it is not called overdue. `SaveJob`, `EnableJob` and `ActivateV1` set `Since` when the job becomes enabled or its schedule changes.

- [ ] **Step 1: Write the failing tests:**

```go
func TestOverdueWhenCronNeverRan(t *testing.T)   // Since 3 days ago, "0 2 * * *", no runs → Overdue
func TestNotOverdueJustAfterEnabling(t *testing.T) // last good run 30 days ago, Since 1 hour ago → not overdue
func TestDisabledIsNeverOverdue(t *testing.T)    // Next is zero too
func TestPartialIsNotGood(t *testing.T)          // Last is partial, Good is the older complete run
func TestOverviewWorksWithoutStorage(t *testing.T) // w.Storage set to an error → no error
func TestOldConfigHasNoSinceLine(t *testing.T)   // config package: zero Since is not written
func TestPrunerAsksStorageOnce(t *testing.T)     // engine: Plan with 3 rule sets → one Sync call in x.log; same result as PlanPrune
func TestContentsOfLocalFile(t *testing.T)       // engine: names of both databases; wrong password → crypt.ErrWrongKey; no opener → ErrNeedKey
```

- [ ] **Step 2:** Run them by name in `./internal/manage ./internal/config ./internal/engine`. Expected: FAIL to compile, undefined names.
- [ ] **Step 3:** Implement. `PlanPrune` becomes `Pruner` plus `Plan`.
- [ ] **Step 4:** Run the three packages. Expected: PASS.
- [ ] **Step 5:** Commit `feat: job status overview and prune preview without repeated listing`.

### Task 4: UI shell: program, screens, tasks

**Files:**
- Create: `internal/ui/ui.go`, `internal/ui/tasks.go`, `internal/ui/style.go`, `internal/ui/table.go`, `internal/ui/ui_test.go`, `internal/ui/drive_test.go`
- Modify: `internal/cli/root.go`, `go.mod`

**Interfaces:**
- Produces:

```go
func Run(ctx context.Context, m *manage.Manager, in io.Reader, out io.Writer) error

type screen interface {
	Init() tea.Cmd                      // also called when it becomes visible again
	Update(msg tea.Msg) (screen, tea.Cmd)
	View(width, height int) string      // body only
	Title() string
	Keys() []key.Binding                // footer, most important first
	Leave() (ask string)                // question before esc or q, "" when free to go
}
func push(s screen) tea.Cmd; func pop() tea.Cmd; func popTo(s screen) tea.Cmd; func replace(s screen) tea.Cmd

type loaded[T any] struct { ID int; Value T; Err error }
func load[T any](t *tasks, f func(context.Context) (T, error)) (id int, cmd tea.Cmd) // background; a run cancels it
func (t *tasks) start(f func(context.Context) error) tea.Cmd  // the foreground operation; ends with doneMsg{Err}
func (t *tasks) stop()                                        // cancels the foreground operation
func (t *tasks) progress() (steps []engine.Step, warnings []string)
func (t *tasks) close()                                       // cancels everything and waits

func clean(s string) string          // control characters and escape codes become "·"
func cut(s string, width int) string // by visible width, ends in "…"

type table struct{ … }  // rows, cursor, up/down/j/k, page keys, home/end; scrolls; optional check boxes
```

Rules: `Engine.Progress` only stores the newest step under a lock; the visible screen reads it five times a second, so a fast upload cannot flood the program. `ctrl+c` acts like `q`. Quitting while an operation runs asks `Stop it and quit?`. `Run` uses `tea.WithContext(ctx)` and `tea.WithoutSignalHandler()`, because `main` already handles signals; after the program ends it always calls `tasks.close()`. A panic in a screen restores the terminal, is logged, and returns an error.

The test driver runs the root model without a terminal: `newUI(t, w)`, `press(keys ...string)`, `typeText(s)`, `paste(s)`, `wait(text)` (at most 5 s), `gone(text)`, `screen() string`. Commands run in goroutines as in the real program. **After every update it fails the test when the screen is wider than 80 or higher than 24, or shows a text listed in `u.secrets`.** This holds for every later task.

- [ ] **Step 1: Write the failing tests** in `ui_test.go`, with a small test-only screen:

```go
func TestSmallWindow(t *testing.T)            // 59×14 → only the "Make this window larger" text; back to 80×24 → screen as before
func TestCleanText(t *testing.T)              // clean("a\x1b[2Jb\nc\x07") has no byte < 0x20 and keeps "a", "b", "c"; "বাংলা 😀" unchanged
func TestCutCountsVisibleWidth(t *testing.T)  // emoji and Bangla: ansi.StringWidth(cut(s, 10)) <= 10
func TestOneOperationAtATime(t *testing.T)    // 3 loads and a start: never two functions running at once; the loads end with context.Canceled
func TestLateAnswerIsIgnored(t *testing.T)    // a load finishes after its screen was left: the next screen does not change
func TestQuitWaitsForCleanup(t *testing.T)    // operation needing 200 ms after cancel: Run returns only after it
func TestQuitAsksDuringOperation(t *testing.T)// q → "Stop it and quit?"; n → operation still running
func TestContextEndStopsEverything(t *testing.T) // cancel ctx during an operation: Run returns an error, operation saw the cancel
func TestPanicRestoresTerminal(t *testing.T)  // Run returns an error; log has the stack; no secret in it
```

and in `internal/cli`:

```go
func TestNoArgumentsWithoutTerminal(t *testing.T) // help, exit 0; the same with a terminal and TERM=dumb
```

- [ ] **Step 2:** Run `go test ./internal/ui ./internal/cli -run '<names>'`. Expected: FAIL, undefined names.
- [ ] **Step 3:** Implement. `cli` gets `var openUI = ui.Run` and calls it from the root command.
- [ ] **Step 4:** Run `go test -race ./internal/ui` and the `cli` test. Expected: PASS.
- [ ] **Step 5:** Commit `feat: terminal UI shell`.

### Task 5: Dashboard

**Files:** Create `internal/ui/dashboard.go`, `internal/ui/dashboard_test.go`

**Interfaces:**
- Consumes: `Manager.Overview`, `load`, `table`.
- Produces: `func newDashboard(u *env) screen`, where `type env struct { m *manage.Manager; tasks *tasks; now func() time.Time }` is passed to every screen.
- Produces: `func when(t, now time.Time) string`: `today 02:00`, `yesterday 02:00`, `tomorrow 02:00`, `3 days ago`, else the date.

The local overview is shown at once and read again every 30 seconds, so runs started by cron appear. The *KEPT* column is loaded one job at a time and shows `…` until known, `?` when storage fails. The line under the table explains the selected job's problem.

- [ ] **Step 1: Write the failing tests:**

```go
func TestDashboardShowsEveryState(t *testing.T)
	// jobs: good, failed, partial, overdue, disabled, disabled because unproven, never run
	// wants "✓", "✗ failed", "! partial", "! overdue", "– disabled", "– password not confirmed", "never"
func TestDashboardOpensWithoutStorage(t *testing.T) // storage blocks: jobs visible, keys work; later an error: "?" and the reason under the table
func TestDashboardSeesCronRuns(t *testing.T)        // state.Record from outside + 30 s tick → new time shown
func TestDashboardWithoutJobs(t *testing.T)         // "No jobs yet" and "n New job"; b, r, p do nothing
func TestDashboardManyJobs(t *testing.T)            // 60 jobs: scrolls, selected one always visible
func TestIdentityWarning(t *testing.T)              // other machine ID: "Nothing is pruned" line and key i
func TestWhen(t *testing.T)                         // across midnight and a year boundary
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: dashboard`.

### Task 6: Progress screen and backup

**Files:** Create `internal/ui/run.go`, `internal/ui/run_test.go`

**Interfaces:**
- Produces: `func newRun(u *env, title, stopQuestion string, f func(context.Context) (outcome, error)) screen` and `type outcome struct { State string /* good, warning, failed */; Lines []string }`. Backup, verify, download, prune, restore and checks all use it.

Shows finished steps with `✓`, the present one with a bar when its size is known, and elapsed time. Results stay until a key is pressed. `esc` asks before stopping; while stopping it shows `Stopping and cleaning up…`.

- [ ] **Step 1: Write the failing tests:**

```go
func TestBackupFromDashboard(t *testing.T)     // b → "complete backup shop_", size; enter → dashboard shows "✓ today"
func TestPartialBackupIsNotGreen(t *testing.T) // one database fails: "! partial", its name and reason; never "✓"
func TestFailedBackupShowsReason(t *testing.T) // storage error text; the database password is not in it
func TestStopBackup(t *testing.T)              // esc, y: "Stopping", then "stopped"; work folder empty; run recorded as failed; webhook called
func TestStopNeedsAnswer(t *testing.T)         // esc, n: the backup goes on and completes
func TestWaitsForOtherRun(t *testing.T)        // lock held elsewhere: "waiting for another run to finish"
func TestManyWarnings(t *testing.T)            // 500 warnings: first ones and "and 480 more, see the log"
func TestDisabledJobCannotRun(t *testing.T)    // b on it: says why and which key enables it
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: run backups from the UI`.

### Task 7: Forms, destinations, notifications

**Files:** Create `internal/ui/form.go`, `internal/ui/settings.go`, `internal/ui/settings_test.go`

**Interfaces:**
- Produces:

```go
func newForm(u *env, title string, groups []*huh.Group, done func() tea.Cmd) *form // esc: back; asks first when something was changed
func confirm(question, yes string, then tea.Cmd) screen
func typeName(question, name string, then tea.Cmd) screen // enter works only when the text equals name
func checked(u *env, what string, test func(context.Context) error, next tea.Cmd) screen // "Testing…"; failure returns to the form with its values
```

Settings menu: Destinations, Notifications, Server name, Export settings, Import settings. Destination form: *S3 storage* (provider list with AWS, Cloudflare R2, Backblaze B2, DigitalOcean, Wasabi, MinIO, Other; region or endpoint only as the provider needs; keys) or *Existing rclone remote*. When editing, an empty secret keeps the saved one and says so.

- [ ] **Step 1: Write the failing tests:**

```go
func TestAddDestination(t *testing.T)             // filled form → "Testing" → saved; the secret key never on screen
func TestBrokenDestinationKeepsInput(t *testing.T)// storage error shown, form still has bucket and key ID, nothing saved
func TestEditDestinationKeepsSecret(t *testing.T) // secret left empty: Secrets.S3 unchanged
func TestChangedBucketWarns(t *testing.T)         // "its backups will no longer be listed or pruned" before saving
func TestRemoveUsedDestination(t *testing.T)      // names the job, stays
func TestAddWebhook(t *testing.T)                 // test message arrives, address hidden while typing
func TestFormValidatesWhileTyping(t *testing.T)   // name "My Bucket!" → reason under the field; cannot go on
func TestLeaveChangedForm(t *testing.T)           // esc → "Discard the changes?"; unchanged form closes at once
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: destinations and notifications in the UI`.

### Task 8: New and changed jobs

**Files:** Create `internal/ui/jobform.go`, `internal/ui/secret.go`, `internal/ui/schedule.go`, `internal/ui/jobform_test.go`

**Interfaces:**
- Consumes: `Manager.SaveJob`, `EnableJob`, `Databases`, `WrongPassword`, `WrongKey`.
- Produces: `func newJobForm(u *env, name string) screen` (empty name: new), `func newSecret(u *env, job, title, secret string, wrong func(string) string, then func() tea.Cmd) screen`,
  `type plan struct { Kind string /* daily, weekly, monthly, hours, custom, none */; Hour, Minute, Day, Every int; Custom string }`, `func (p plan) Cron() string`, `func readPlan(cron string) plan`.

New job, one question group per page: name → what (database, files, both) → connection → **databases picked from the server's list**, or *all, also ones made later* → paths and excludes → destination (or *add one now*) → schedule → encryption → retention with the optional size limit → notify after good backups too → review → save. Then the secret screen, `TestJob`, and `Run the first backup now?`.

An existing job opens as a menu of these parts, so one thing can be changed alone; it can hold several sources. The secret is on a line of its own without a border, so selecting it with the mouse copies only the secret. The review page and the encryption page say plainly: `Without the key nobody can ever open these backups, not even you.`

- [ ] **Step 1: Write the failing tests:**

```go
func TestNewDatabaseJob(t *testing.T)          // whole flow; job saved, enabled, cron line there, checks shown, first backup offered
func TestNewKeyJob(t *testing.T)               // private key shown once; pasted back → enabled; key in no file under home
func TestLeaveSecretScreen(t *testing.T)       // esc: job saved but disabled; dashboard "password not confirmed"; key e shows the password job's proof question again
func TestLeaveKeyScreen(t *testing.T)          // same for a key job: e offers "paste the key" or "make a new key"
func TestWrongProof(t *testing.T)              // reason shown, can try again without limit, job still disabled
func TestSecretLineIsAlone(t *testing.T)       // the line holding it, trimmed, equals the secret; also for a 74-character key at 80 columns
func TestConnectionErrorStaysInForm(t *testing.T) // ping fails: reason, form keeps host and user
func TestDatabaseNamesAreCleaned(t *testing.T) // server returns "a\x1b[2J": shown clean, saved with its exact name
func TestPickAllDatabases(t *testing.T)        // Source.All true, Databases empty
func TestEditOnlyRetention(t *testing.T)       // everything else, also secrets and proof state, unchanged
func TestNewPasswordProvedFirst(t *testing.T)  // editing: esc on the secret screen leaves the old password current
func TestPlanRoundTrip(t *testing.T)
	// daily 02:30 "30 2 * * *"; weekly Sunday "0 3 * * 0"; monthly day 1 "0 4 1 * *"; every 6 hours "0 */6 * * *"
	// readPlan("0 3 * * 7") is weekly Sunday; readPlan("5 4 1,15 * *") is custom and stays the same text
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. "Every N hours" offers 1, 2, 3, 4, 6, 8, 12 only, since cron cannot space other numbers evenly.
- [ ] **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: create and change jobs in the UI`.

### Task 9: Job detail and its backups

**Files:** Create `internal/ui/job.go`, `internal/ui/job_test.go`

**Interfaces:**
- Consumes: `Engine.List`, `Pin`, `Verify`, `Download`, `DeleteV1`, `TestJob`; `Manager.EnableJob`, `DisableJob`, `RemoveJob`.
- Produces: `func newJob(u *env, l engine.Location) screen`. With `l.Server` set it is another server's job: only details, verify, download and restore are offered.

Lists complete, partial, broken and pinned backups, incomplete uploads and v1 ZIPs. `enter` shows one backup: databases, files, sizes, what is missing and why. Keys: `b` back up, `r` restore, `p` prune, `space` pin, `v` verify, `d` download, `e` edit or enable, `t` test, `x` more (disable, remove, v1 backups). The v1 screen shows the total size, check boxes and what the selection frees.

- [ ] **Step 1: Write the failing tests:**

```go
func TestBackupListShowsEveryKind(t *testing.T)  // "complete", "partial", "broken: archive missing", "pinned", "incomplete upload", "v1"
func TestPinKeepsCursor(t *testing.T)            // space: "pinned", same row selected
func TestVerifyDamagedBackup(t *testing.T)       // "✗", "SHA-256"
func TestDownloadAsksFolder(t *testing.T)        // default is the present folder; result shows the full path
func TestDeleteV1(t *testing.T)                  // two of three chosen, total shown, confirm; only those two gone
func TestRemoveJobKeepsBackups(t *testing.T)     // typed name; job gone, files still in the bucket, text says so
func TestOtherServersJobIsReadOnly(t *testing.T) // no b, p, space, e, x
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: job screen`.

### Task 10: Prune

**Files:** Create `internal/ui/prune.go`, `internal/ui/prune_test.go`

**Interfaces:** Consumes `Engine.Pruner`, `Engine.Prune`, `Manager.SaveJob`.

The screen drawn in the spec. `tab` moves between the numbers, typing or `+`/`-` changes them, the list follows at once. When numbers were changed, `enter` asks: `Prune and save these numbers` or `Prune once with them`. The final question names the count and size.

- [ ] **Step 1: Write the failing tests:**

```go
func TestPrunePreviewFollowsNumbers(t *testing.T) // daily 7 → 1: DELETE rows and totals change; storage listed once
func TestPruneDeletesOnlyWhatWasShown(t *testing.T) // bucket afterwards = the KEEP rows
func TestPruneAllZeros(t *testing.T)              // reason shown, enter does nothing
func TestPruneSavesNumbers(t *testing.T)          // both answers: job changed / job unchanged
func TestPruneNothingToDo(t *testing.T)           // "Nothing to delete"
func TestPruneOverLimit(t *testing.T)             // "still … over the size limit"
func TestPruneRefusedOnCopiedServer(t *testing.T) // other machine ID: the reason, and nothing deleted
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: prune screen with live preview`.

### Task 11: Restore

**Files:** Create `internal/ui/restore.go`, `internal/ui/restore_test.go`

**Interfaces:** Consumes `Engine.Restore`, `Contents`, `Connection`, `Browse`; `manage.Unlock`, `Manager.Databases`.
Produces: `func newRestore(u *env, l engine.Location, id string) screen`.

Flow: backup (skipped when already chosen) → contents (databases and paths with check boxes) → for each database *New database* (name suggested as `<name>_restored`, checked against the server's list) or *Replace it* → files: folder, or original place → review → confirm → run → result. *From a file on this server* starts from a path. *Another database server* takes a connection for this restore only.

What the engine asks for is asked and the restore goes on: password or key (hidden, or a file path for a key), admin account (`used for this restore only`), missing roles. Replacing a database needs its name typed; the question says that connected users are disconnected and that a safety copy is kept for 7 days. When disk space for the safety backup is short, the result offers *Go on without a safety backup*, and that needs the name typed again.

- [ ] **Step 1: Write the failing tests:**

```go
func TestRestoreIntoNewDatabase(t *testing.T)    // from the dashboard with r: at most 6 key presses when the job has one database, suggested name kept
func TestRestoreNameWithColon(t *testing.T)      // database "a:b" restored as "c:d" under exactly those names
func TestRestoreExistingName(t *testing.T)       // new name that exists: refused in the form
func TestReplaceNeedsTypedName(t *testing.T)     // enter with a wrong name does nothing; right name → replaced, safety file path shown
func TestRestoreRollback(t *testing.T)           // load fails: "✗", "the old data is back", old data there
func TestRestoreAsksForKey(t *testing.T)         // key job: wrong key → reason and asked again; right → done; key in no file and not on screen
func TestRestoreAsksForAdmin(t *testing.T)       // NeedAdminError → form → done; account not in the settings
func TestRestoreAsksForRoles(t *testing.T)       // names listed; y → created
func TestRestoreSeveralOneFails(t *testing.T)    // each with its own ✓ or ✗
func TestRestoreFilesInPlace(t *testing.T)       // warns "files with the same name are replaced"; confirm
func TestRestoreV1Zip(t *testing.T)              // listed, restored with the saved v1 password
func TestRestoreLocalFile(t *testing.T)          // without any settings; databases listed after the password
func TestRestoreWithoutSafety(t *testing.T)      // too little space: offered, name typed again
func TestStopRestoreRollsBack(t *testing.T)      // esc, y while loading: old data back
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: restore flow`.

### Task 12: First-run setup, lost server, v1, server name, settings files, logs

**Files:** Create `internal/ui/setup.go`, `internal/ui/setup_test.go`, `internal/ui/logs.go`, `internal/ui/logs_test.go`; modify `internal/ui/settings.go`

**Interfaces:** Consumes `Manager.FindV1`, `SaveV1`, `ActivateV1`, `SetServer`, `Export`, `ReadExport`, `Load`, `Log.Tail`; `engine.Adopt`, `SetupIdentity`, `KeepIdentity`, `Browse`.

Without settings the UI opens setup, which asks what this server is:

1. **Set up a new server:** missing tools named with the package to install → server name (host name suggested) → destination → first job → first backup → dashboard.
2. **Restore from a server that is gone:** destination → servers and jobs found there → restore; then offers to continue that server's identity, asking whether it is gone for good.
3. **Take over Snapback v1:** offered first when v1 is found. Shows what will be imported and the advice to change passwords → password when v1 had none → test → *Switch now* or *Later*. A failed step leaves v1 in charge and says so.
4. **Load an exported settings file.**

Setup can be left at any point; the next start goes on where settings are missing. The server screen handles rename (`a new, empty backup folder`), copied and moved machines. The log screen shows the last 200 lines, scrolls, and `/` filters.

- [ ] **Step 1: Write the failing tests:**

```go
func TestFirstRunToFirstBackup(t *testing.T)    // empty home → complete backup in the bucket, dashboard shows it
func TestSetupGoesOn(t *testing.T)              // quit after the destination; new start opens at the first job
func TestMissingToolIsNamed(t *testing.T)       // no rclone: name and install command; "check again" key
func TestLostServer(t *testing.T)               // backups of old-1a2b3c in the bucket → restored database; adopt → same folder used
func TestAdoptNeedsAnswer(t *testing.T)         // "n": own identity made, old folder untouched
func TestV1Takeover(t *testing.T)               // cron line replaced, config.conf.v1 is 0600
func TestV1TestFails(t *testing.T)              // crontab unchanged; "v1 stays in charge"
func TestV1WithoutSchedule(t *testing.T)        // schedule cron cannot be read: asks for one before switching
func TestExportImport(t *testing.T)             // with secrets: password asked twice, file does not contain a secret; import asks before replacing
func TestCopiedServer(t *testing.T)             // i: "It is a copy" → new folder; "It moved" → same folder, pruning works again
func TestLogs(t *testing.T)                     // newest at the bottom, "/failed" filters, 10 MB log opens
```

- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run `go test -race ./internal/ui`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: first-run setup, v1 takeover and logs in the UI`.

### Task 13: The real program in a terminal, documents, finish

**Files:**
- Create: `test/e2e/ui_test.go`, `internal/ui/leak_test.go`
- Modify: `test/e2e/e2e_test.go` (memory), `README.md`, `docs/superpowers/specs/2026-12-31-snapback-v2-design.md` (memory numbers only)

**Interfaces:** Consumes the `machine` helper of `e2e_test.go`. The pseudo-terminal tests judge by settings files, bucket and database, and use the screen only to know when to type.

- [ ] **Step 1: Write the tests** (tag `integration`):

```go
func TestUIFirstBackup(t *testing.T)     // real database: setup → job → backup → restore as a new database; rows equal
func TestUIHangup(t *testing.T)          // close the terminal during a backup: process ends within 35 s, no work folder, run recorded as failed, next backup complete
func TestUIHangupDuringReplace(t *testing.T) // close it while a dump loads over a database: old data is back
func TestUINoSecretLeaks(t *testing.T)   // ps of every child, logs, settings: no database password, backup password or key; terminal output holds the new password only once shown
func TestUIMemory(t *testing.T)          // idle 10 s on the dashboard < 40 MB; back up 400 MB from the UI within TestMemoryStaysLow's limit
```

and, untagged, `TestNoGoroutineLeaks` in `internal/ui`: open and leave every screen 20 times; goroutine count returns to the start.

- [ ] **Step 2:** Run `go test ./internal/ui -run Leaks` and `go test -tags integration ./test/e2e -run UI`. Fix what fails, each defect first as a test in the package it belongs to.
- [ ] **Step 3: README:** the UI comes first under *First backup* and *Restore*, the commands after it; the three pictures above; a table of keys; remove the UI from *Not there yet*. `TestCommandsAreDocumented` must still pass.
- [ ] **Step 4: Look at it.** Open every screen in a real terminal at 80×24 and 200×50, on dark and light backgrounds and with `NO_COLOR=1`. Correct what is cut off, unclear or unreadable.
- [ ] **Step 5:** Run lint, `go vet ./...`, `go test -race ./...` and `go test -tags integration ./...`. Expected: all PASS, 0 issues.
- [ ] **Step 6:** Commit `feat: terminal UI proven end to end`, push `v2`. Expected: CI green.
- [ ] **Step 7:** Final review of the stage by one fresh Opus reviewer at normal effort, one fix pass, then report to the owner with screen pictures.
