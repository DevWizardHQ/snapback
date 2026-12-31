# Snapback v2 Stage 3: Install, Update, Rollback Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One command installs Snapback or upgrades v1, the program updates and rolls back itself, and the first beta is ready to publish.

**Architecture:** The install script only downloads, checks and starts the new program; every decision about an existing install is made in Go, where it is tested. `internal/update` finds, downloads, checks and swaps releases. `manage` wraps it for the commands and the UI. v1 stays in its place, and in charge, until its replacement was tested and the person switches.

**Tech Stack:** Go 1.27, `golang.org/x/mod/semver` (new, version order), POSIX `sh`, GoReleaser v2, GitHub Actions. Everything else is in the project already.

**Spec:** `docs/superpowers/specs/2026-12-31-snapback-v2-design.md`, sections *Install, update, rollback*, *Commands*, *Project move*, *Testing*, *Build order*.

## Global Constraints

- `main` and the root `install.sh` do not change before 2.0.0. The new script lives in `scripts/install.sh` and is attached to each release. At 2.0.0 it replaces the root file.
- Betas are GitHub pre-releases, so v1 servers are never offered one.
- Updates are never applied without the user asking.
- `uninstall` never deletes remote backups and asks before deleting settings.
- No secret in process arguments, logs, notifications, error text or `config show`.
- Little memory, no leaks: downloads are streamed; idle UI under 40 MB.
- **New rule for every later stage:** a new key in `config.toml` or `secrets.toml` raises `config.CurrentVersion`. The old program refuses unknown keys, so without this a rollback would leave it unable to start.
- Works at 80×24. Program text is English. Exit codes: 0 done, 1 failed, 2 usage, 3 partial.
- Comments: none by default, at most 2 lines. One README, no separate guides.

## Review Focus

1. **The connection drops, the disk fills or the server restarts during an update:** the old program still runs and no half-written file is left in its place. (Tasks 3, 4)
2. **v1's cron line fires after the install but before the switch:** v1 makes its backup as before. (Tasks 8, 10)
3. **The install runs without a terminal (cloud-init, Ansible, CI):** it ends by itself, never waits for an answer, and prints the next step. (Tasks 9, 10)
4. **The new program cannot run on this server, or cannot read its settings:** nothing is replaced, and the reason is shown. (Tasks 3, 4)
5. **Rollback after an update that changed the settings format:** the person reads what will be lost before agreeing. (Tasks 4, 5, 6)

## Decisions to confirm

These are the designer's choices **[call]**; the owner can change any of them when approving.

| Choice | Why | Cost |
|---|---|---|
| The dashboard looks for a new version at most once a day and shows one line. It installs nothing. | Otherwise security fixes go unnoticed on client servers | One request a day to GitHub, only while the UI is open; it carries no data about the server |
| A beta install is offered betas and stable versions; a stable install only stable ones | No extra setting | Going from stable to beta needs the beta install command |
| `~/bin` is not added to `PATH` automatically; the line to add is printed | Never edit a person's shell files | One manual step for user installs |
| The five small defects left from stage 2 are Task 1 | They are known, and the beta should not carry them | About one task more; it can be dropped |
| The old v1 command is kept as a file, not as something `rollback` returns to | v1 and v2 settings differ | Going back to v1 is manual |

## How it looks

```
$ curl -fsSL https://github.com/DevWizardHQ/snapback/releases/download/v2.0.0-beta.1/install.sh | sudo sh -s -- v2.0.0-beta.1
Snapback 2.0.0-beta.1 for linux amd64
✓ downloaded
✓ SHA-256 is correct
✓ installed as /usr/local/bin/snapback
Starting the setup…
```

With v1 on the server:

```
✓ installed as /usr/local/bin/snapback-v2
Snapback 1 was found and stays in charge until you switch.
Starting the takeover…
```

```
 Update ────────────────────────────────────────────────── web-1-a1b2c3

   Installed   2.0.0
   New         2.0.1, published 2027-01-12

   Fixes
   · restore: keep the old data when the connection drops
   · ui: show long paths in full

   The present version is kept, so you can go back.

 enter Update  p Go back to 2.0.0-beta.3  ↑/↓ Scroll  esc Back
```

## File Structure

| Path | Responsibility |
|---|---|
| `internal/update/release.go` | Find releases on GitHub, order versions, notes |
| `internal/update/download.go` | Download, SHA-256, unpack one file |
| `internal/update/swap.go` | Trial run, atomic swap, previous version, rollback |
| `internal/manage/install.go` | Update, rollback, uninstall and first install for commands and UI |
| `internal/manage/tools.go` | Which programs are missing and the command that installs them |
| `internal/cli/install.go` | `update`, `rollback`, `uninstall`, hidden `self-check` and `self-install` |
| `internal/ui/update.go` | Update screen and daily notice |
| `internal/ui/tools.go` | Offer and run the install command |
| `scripts/install.sh` | Detect system, download, check, hand over |
| `test/install/` | Runs the script and a v1 upgrade in real distributions |
| `.goreleaser.yaml`, `.github/workflows/{go,release}.yml` | Build, attach the script, test the install |

---

### Task 1: Defects left from the stage 2 review

**Files:** Modify `internal/cli/backup.go`, `internal/ui/{ui,tasks,run,restore}.go`, `internal/manage/transfer.go`; tests beside them.

- [ ] **Step 1: Write the failing tests:**

```go
func TestListCleansServerNames(t *testing.T)          // cli: a folder "web\x1b[2J" in storage prints without the escape code
func TestErrorHasNoForeignLines(t *testing.T)         // ui: a database named "a\n✓ complete" stays on one line in the result
func TestEveryWarningIsLogged(t *testing.T)           // ui: 25 engine warnings: 20 on the screen, 25 in the log
func TestRestoreForgetsOtherServer(t *testing.T)      // ui: "On another server" → esc → "How?" again offers "Replace the present databases"
func TestImportedJobIsNotOverdue(t *testing.T)        // manage: an export from 60 days ago is loaded; Overview says Overdue == false
```

- [ ] **Step 2:** Run each by name. Expected: all FAIL.
- [ ] **Step 3: Implement.** `list` uses the same cleaning as the UI: move `clean` to `runner.Clean(string) string` and call it from both. `tasks.step` writes each warning to the log as it comes; `runScreen.finish` stops logging those. `Manager.Load` sets `Since` to now for every enabled job.
- [ ] **Step 4:** Run the five tests and `go test ./internal/cli ./internal/ui ./internal/manage`. Expected: PASS.
- [ ] **Step 5:** Commit `fix: close the small findings of stage 2`.

### Task 2: Find a newer release

**Files:** Create `internal/update/release.go`, `internal/update/release_test.go`. Modify `go.mod`.

**Interfaces — Produces:**

```go
type Release struct {
	Version   string // without "v"
	Notes     string // of every version between the installed one and this, newest first
	Published time.Time
}
type Client struct {
	API, Site string // set at build time by tests only
	HTTP      *http.Client
	OS, Arch  string
}
func New() *Client
func (c *Client) Newest(ctx context.Context, current string) (*Release, error) // nil: nothing newer
var ErrOwnBuild = errors.New("this Snapback was not installed from a release, so it cannot update itself")
```

- [ ] **Step 1: Write the failing tests** against an `httptest` server:

```go
func TestNewest(t *testing.T) // table, installed → offered
// 2.0.0        with 2.0.1, 2.1.0-beta.1            → 2.0.1
// 2.0.0-beta.2 with 2.0.0-beta.10, 2.0.0-beta.9    → 2.0.0-beta.10
// 2.0.0-beta.2 with 2.0.0                          → 2.0.0
// 2.0.1        with 2.0.1, 2.0.0, v1.0.2, V1.0.0   → nil
// 2.0.0        with a draft 2.0.1, a tag "nightly" → nil
func TestNotesOfSkippedVersions(t *testing.T) // 2.0.0 with 2.0.1 and 2.0.2: both notes, 2.0.2 first
func TestNewestErrors(t *testing.T)           // offline, 403 with rate limit, 500, broken JSON, 5 MB answer: a sentence that says what to do; nothing hangs past 15 s
func TestOwnBuild(t *testing.T)               // current "2.0.0-dev" → ErrOwnBuild, no request sent
```

- [ ] **Step 2:** Run `go test ./internal/update`. Expected: FAIL, undefined.
- [ ] **Step 3: Implement.** One request: `GET {API}/releases?per_page=30`, `User-Agent: snapback/<version>`, no other data. Read at most 2 MB. A release without the archive for this system is skipped.
- [ ] **Step 4:** Run it again. Expected: PASS. Commit `feat: find newer releases`.

### Task 3: Download, check and try

**Files:** Create `internal/update/download.go`, `internal/update/download_test.go`. Modify `internal/cli/root.go`; create `internal/cli/install.go` with `self-check`.

**Interfaces — Produces:**

```go
// Download leaves the checked program as a new 0755 file in dir and returns its path.
func (c *Client) Download(ctx context.Context, version, dir string, progress func(done, total int64)) (string, error)
// Try runs "self-check" of the new program: it starts, has this version and can read the present settings.
func Try(ctx context.Context, r runner.Runner, file, version string) error
```

`snapback self-check` (hidden) prints `ok <version>`; it loads the settings when there are any, and changes nothing.

- [ ] **Step 1: Write the failing tests:**

```go
func TestDownload(t *testing.T)            // file is the program, 0755, progress ends at total
func TestDownloadLeavesNothing(t *testing.T) // wrong SHA-256, no line in checksums.txt, cut connection, cancel, no "snapback" in the archive, link instead of a file: error and an empty dir
func TestDownloadLimit(t *testing.T)       // an entry that unpacks to more than 200 MB is refused
func TestOnlyHTTPS(t *testing.T)           // a redirect from https to http is refused
func TestTry(t *testing.T)                 // exits 1, prints another version, never ends (stopped after 10 s): error says the installed version stays
func TestSelfCheck(t *testing.T)           // cli: valid settings → "ok 2.0.0-dev"; broken settings → exit 1; no settings → ok; files unchanged
```

- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3: Implement.** URLs are built from `Site`, tag and `snapback_<version>_<os>_<arch>.tar.gz`; addresses in the API answer are not used. The archive is hashed while it is unpacked, and the file is only kept when the sum is right. `dir` is the folder of the installed program: the swap is then a rename, and `/tmp` may be `noexec`.
- [ ] **Step 4:** Run them again. Expected: PASS. Commit `feat: download and check a release`.

### Task 4: Swap, previous version, rollback

**Files:** Create `internal/update/swap.go`, `internal/update/swap_test.go`. Modify `internal/paths/paths.go` (`Previous() string`: `<StateDir>/previous`, 0700).

**Interfaces — Consumes:** `Try`, `state.Lock`. **Produces:**

```go
type Install struct {
	Paths   paths.Paths
	Binary  string // links resolved
	Version string
	Run     runner.Runner
	Waiting func()
}
type Saved struct {
	Version  string // program that is kept
	Settings int    // newest settings format it can read
	When     time.Time
}
func (in Install) Replace(ctx context.Context, file, version string) error
func (in Install) Previous() (*Saved, error) // nil: none
func (in Install) Rollback(ctx context.Context) (settingsReplaced bool, err error)
```

`previous/` holds `snapback`, `config.toml`, `secrets.toml` (both `0600`) and `info.json`.

- [ ] **Step 1: Write the failing tests:**

```go
func TestReplaceAndRollback(t *testing.T)    // 1→2: Binary is 2, previous 1; rollback: Binary is 1, previous 2; rollback again: 2
func TestReplaceStopsBeforeSwap(t *testing.T) // Try fails, previous/ cannot be written, folder is read-only: Binary unchanged, new file removed; read-only says "sudo"
func TestReplacePutsBack(t *testing.T)       // the installed file does not start after the rename: old one is back
func TestReplaceWaitsForBackup(t *testing.T) // the lock is taken: Waiting is called, swap happens after it is free
func TestRollbackSettings(t *testing.T)      // same format: settings stay as they are now; newer format: the kept copies return, the present ones are saved beside them as config.toml.<version>
func TestBinaryBehindLink(t *testing.T)      // /usr/local/bin/snapback is a link: its target is replaced, the link stays
```

- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3: Implement.** Order in `Replace`: `Try` → lock → copy program and settings to `previous.new/`, sync → rename to `previous/` → rename the new program over the old → run its `version` → on failure put the old one back.
- [ ] **Step 4:** Run them with `-race`. Expected: PASS. Commit `feat: atomic update with rollback`.

### Task 5: Commands

**Files:** Create `internal/manage/install.go`, `internal/manage/install_test.go`. Modify `internal/cli/install.go`, `internal/cli/cli_test.go`, `cmd/snapback/main.go`.

**Interfaces — Produces:**

```go
func (m *Manager) FindUpdate(ctx context.Context) (*update.Release, error)
func (m *Manager) Update(ctx context.Context, version string) error // reports "download" steps through Eng.Progress
func (m *Manager) Previous() (*update.Saved, error)
func (m *Manager) Rollback(ctx context.Context) (settingsReplaced bool, err error)
func (m *Manager) Uninstall(ctx context.Context, settings bool) ([]string, error) // what was removed
```

| Command | Behaviour |
|---|---|
| `snapback update` | shows versions and notes, asks, updates. `--check` only shows; `--yes` does not ask. Alias `upgrade`, as in v1 |
| `snapback rollback` | says which version comes back and what happens to the settings, asks; `--yes` |
| `snapback uninstall` | removes the cron entries, the program and `previous/`; keeps settings and logs. `--delete-settings` also removes those, after the server's name is typed; `--yes` does not replace that name |

- [ ] **Step 1: Write the failing tests:**

```go
func TestUpdateCommand(t *testing.T)          // asks; "n" changes nothing; --yes updates; newest already → exit 0, "is the newest version"
func TestUpdateWithoutTerminal(t *testing.T)  // no --yes: exit 2, names --yes
func TestRollbackCommand(t *testing.T)        // names version and settings; none kept → exit 1
func TestUninstallKeepsSettings(t *testing.T) // cron entries gone first, program gone, settings and bucket unchanged, prints where the settings are
func TestUninstallDeletesSettings(t *testing.T) // warns that the backup passwords are lost; wrong name → nothing is removed at all
func TestUninstallFailsWhole(t *testing.T)    // cron cannot be written: program and settings stay, exit 1
func TestUpdateNeedsRights(t *testing.T)      // program owned by root, run as a user: error with sudo
```

- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3: Implement.** `uninstall` takes the run lock, so it never removes a program that is making a backup.
- [ ] **Step 4:** Run `go test ./internal/manage ./internal/cli`. Expected: PASS. Commit `feat: update, rollback and uninstall commands`.

### Task 6: Update screen and daily notice

**Files:** Create `internal/ui/update.go`, `internal/ui/update_test.go`. Modify `internal/ui/{dashboard,ui}.go`, `internal/cli/root.go`, `internal/ui/leak_test.go`.

**Interfaces — Consumes:** the `manage` functions of Task 5, `runScreen`, `pager`. **Produces:** `ui.ErrRestart`, returned by `ui.Run`; `cli` then replaces the process with the program at `Manager.Binary` and the same arguments.

- [ ] **Step 1: Write the failing tests:**

```go
func TestUpdateScreen(t *testing.T)        // u → versions and notes → enter → steps → "is installed" → r Restart → Run returns ErrRestart
func TestUpdateScreenStates(t *testing.T)  // newest already; offline (error, ctrl+r reads again); own build; no rights
func TestNotesAreHarmless(t *testing.T)    // notes with escape codes and 500 lines: clean, scroll
func TestGoBack(t *testing.T)              // p → names what happens to the settings → y → done
func TestDailyNotice(t *testing.T)         // "Version 2.0.1 is available: press u"; second start within 24 h sends no request; offline shows nothing; a slow answer never delays keys or a backup
func TestStopDownload(t *testing.T)        // esc during the download: old program stays, no file left
```

- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3: Implement.** The daily look does not use the single turn of `tasks`, ends after 5 s, and keeps its answer in `<StateDir>/update.json`. Add the update screen to the walk of `TestNoGoroutineLeaks`.
- [ ] **Step 4:** Run `go test -race ./internal/ui -run 'Update|Notes|GoBack|Daily|Download|Leaks'`. Expected: PASS. Commit `feat: update screen`.

### Task 7: Install missing tools

**Files:** Create `internal/manage/tools.go`, `internal/manage/tools_test.go`, `internal/ui/tools.go`, `internal/ui/tools_test.go`. Modify `internal/ui/{setup,jobform,secret}.go`, `internal/storage/rclone.go`, `internal/cli/root.go` (PATH).

**Interfaces — Produces:**

```go
type Tool struct{ Name, Problem, Command string } // Command is empty when Snapback knows none
func (m *Manager) MissingTools(kinds ...string) []Tool // rclone, crontab, and the clients of these database types
```

Packages:

| Need | apt | dnf, yum | apk | pacman | zypper | brew |
|---|---|---|---|---|---|---|
| rclone | rclone | rclone (EPEL) | rclone | rclone | rclone | rclone |
| crontab | cron | cronie | (built in) | cronie | cronie | (built in) |
| mysql | default-mysql-client | mysql | mysql-client | mariadb-clients | mariadb-client | mysql-client |
| mariadb | mariadb-client | mariadb | mariadb-client | mariadb-clients | mariadb-client | mariadb |
| postgresql | postgresql-client | postgresql | postgresql-client | postgresql | postgresql | libpq |

Check each name in its distribution during Task 10, and correct the table there.

**rclone's age matters.** Snapback uses `lsjson --stat`, which came with rclone 1.57. Ubuntu 22.04 packages 1.53.3, Ubuntu 24.04 and Debian 12 package 1.60.1. Step 1 finds the oldest version that passes the storage tests; an older or missing package leads to rclone's own installer, `curl -fsSL https://rclone.org/install.sh | bash`.

- [ ] **Step 1:** Run `go test -tags integration ./internal/storage` with rclone 1.53.3, 1.57.0 and 1.60.1 in a container in CI. Write the oldest one that passes into `storage.OldestRclone`. Expected: 1.53.3 fails, 1.60.1 passes. If 1.60.1 fails, change the call so that it passes.
- [ ] **Step 2: Write the failing tests:**

```go
func TestMissingTools(t *testing.T)     // table: each package manager and need → exact command; user install → "sudo …" (not for brew); unknown system → no command, name of the tool
func TestOldRclone(t *testing.T)        // 1.53.3 → problem names both versions, command is rclone's installer
func TestInstallOffer(t *testing.T)     // welcome: command is shown, i asks, y runs exactly that command, then looks again
func TestInstallFails(t *testing.T)     // the command fails: its exit is shown, the setup can go on and be left
func TestJobFormOffersClient(t *testing.T) // pg_dump is missing in the database step: offered there, typed input is kept
```

- [ ] **Step 3: Implement.** The command runs with `tea.ExecProcess`, so the person sees the package manager and can answer it and `sudo`. For a piped command `sudo` goes before `bash`, not before `curl`. On apt it starts with `apt-get update &&`. Add the `mysql-client` and `libpq` folders of Homebrew to the search path, because Homebrew does not link them.
- [ ] **Step 4:** Run them. Expected: PASS. Commit `feat: install missing tools from the setup`.

### Task 8: Install beside v1 and switch

**Files:** Modify `internal/manage/{install,manage,transfer}.go`, `internal/cli/{install,config}.go`, `internal/ui/setup.go`, `internal/v1/import.go`; tests beside them.

**Why:** v1 and v2 are both called `snapback` in the same folder. Putting v2 there at once would make v1's cron line start a v2 without settings: no backup until somebody finishes the setup.

**Interfaces — Produces:**

```go
type Existing int // Nothing, V1Script, V2Program, Foreign
func LookAt(file string) (Existing, error) // reads at most the first 4 KB; never runs it as another user's script
func (m *Manager) SelfInstall(ctx context.Context, dir string) (placed string, err error)
```

`Manager.Binary` becomes `<dir>/snapback` when the program runs as `<dir>/snapback-v2`, so cron never names the temporary file.

| Found at `<dir>/snapback` | `self-install` does |
|---|---|
| nothing | puts the program there |
| v2 | `Install.Replace`, so the old version can come back |
| v1 script | puts the program beside it as `snapback-v2`; v1 is not touched |
| anything else | stops, names the file |

`ActivateV1` gains the switch of the command: new job enabled → v1 script moved to `<StateDir>/v1/snapback` → program renamed to `snapback` → cron written → v1's cron line removed. A failing step undoes those before it, and v1 stays in charge.

- [ ] **Step 1: Write the failing tests:**

```go
func TestSelfInstall(t *testing.T)        // the four rows above
func TestV1StaysUntilSwitch(t *testing.T) // after self-install and import-v1: v1 script and crontab byte for byte the same
func TestSwitchCommand(t *testing.T)      // after the switch: snapback is v2, snapback-v2 is gone, cron names <dir>/snapback, v1 script is kept 0600
func TestSwitchFails(t *testing.T)        // table: fails at each of the five steps → script, crontab and job as before
func TestImportWithoutTerminal(t *testing.T) // v1 without ZIP password, no terminal: stops, v1 in charge, exit 1
```

- [ ] **Step 2:** Run them. Expected: FAIL. **Step 3:** Implement. **Step 4:** Run them. Expected: PASS.
- [ ] **Step 5:** Commit `feat: take over from v1 without a gap`.

### Task 9: The install script

**Files:** Create `scripts/install.sh`, `test/install/script_test.go` (tag `integration`; serves release files from a local folder).

Requirements:

- POSIX `sh`, `curl` or `wget`, `tar`, `sha256sum` or `shasum`. All of it is inside `main`, called on the last line, so a cut download does nothing.
- Without a version it uses the newest stable release: it reads `releases/latest/download/checksums.txt` and takes the version from the file name. No API call, so no rate limit and no `jq`. While the newest stable release is still v1, it stops and says to name a beta version.
- Root: `/usr/local/bin`. Otherwise `~/bin`, created when missing, with the `PATH` line printed when needed.
- The temporary file is in the target folder and is removed at any exit.
- It ends with `"$file" self-install`, then starts the setup with `</dev/tty` when there is a terminal, and otherwise prints the command to run.
- Root through `sudo` while the calling user has a v1 or v2 user install: it says so and asks. Without a terminal it stops, unless `--separate` is given.
- Not root while this server has a root install: it stops and says `sudo`.
- `sudo`'s `PATH` lacks `/usr/local/bin` on RHEL-like systems: it prints the full path to use.
- It has no line that v1's updater would extract.

- [ ] **Step 1: Write the failing tests:**

```go
func TestScriptInstalls(t *testing.T)        // newest and a named version; curl only; wget only; newest is v1 → exit 1, names the way out
func TestScriptRefuses(t *testing.T)         // wrong sum, 404, unknown system (uname replaced): exit 1, nothing left, an old install still works
func TestScriptCutAnywhere(t *testing.T)     // the script cut after every line, run in an empty home: no file is made
func TestScriptWithoutTerminal(t *testing.T) // stdin is a pipe: ends within 10 s and prints the next step
func TestScriptOpensSetup(t *testing.T)      // in a pseudo-terminal, script from a pipe: the Welcome screen appears and takes keys
func TestScriptUserAndRoot(t *testing.T)     // the two mixed cases above
func TestV1UpdaterFailsSafely(t *testing.T)  // v1's "snapback update" gets this script as main/install.sh: exit 1, v1 unchanged and still works
```

- [ ] **Step 2:** Run them. Expected: FAIL. **Step 3:** Write the script. **Step 4:** Run them and `shellcheck -s sh scripts/install.sh`. Expected: PASS, no findings.
- [ ] **Step 5:** Commit `feat: one-line install`.

### Task 10: Release files and real distributions

**Files:** Modify `.goreleaser.yaml`, `.github/workflows/{go,release}.yml`. Create `test/install/run.sh`, `test/install/lifecycle.sh`.

- [ ] **Step 1: Release files.** `release.extra_files` and `checksum.extra_files` attach `scripts/install.sh`. The release header shows the install command for that version, and for stable releases the line for v1 users: "`snapback update` of v1 cannot install v2; run this command instead". The checksum file stays `checksums.txt`.
- [ ] **Step 2: A job `install` in `go.yml`.** It builds two versions with `goreleaser --snapshot` (2.0.0-beta.1 and 2.0.0-beta.2; `update.Client` addresses set with `-ldflags` to a local server) and runs `lifecycle.sh` as root in containers, in parallel: Ubuntu 22.04 and 24.04, Debian 12 and 13, AlmaLinux 9, Fedora, Alpine.

`lifecycle.sh`: install without a terminal → set up with commands → install the offered tools → backup → update to beta.2 → backup → rollback → backup → uninstall → settings and backups are still there, no cron entry. On Ubuntu 24.04 also: install v1 → v1 backup → run the script → v1 cron command still makes a v1 backup → switch → v2 backup → v1 ZIP is listed and restored.

- [ ] **Step 3:** Run one container by hand in CI first (`workflow_dispatch`), then all. Correct the package table of Task 7 with what is found. Expected: all green within 6 minutes, using the caches that exist.
- [ ] **Step 4:** `release.yml` needs the `install` job before it publishes. Commit `ci: test install, upgrade, update and rollback on real systems`.

### Task 11: Documents and finish

**Files:** Modify `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `docs/superpowers/specs/2026-12-31-snapback-v2-design.md` (only: script place, `snapback-v2`, settings-format rule).

- [ ] **Step 1: README:** *Install* starts with the one command (beta link until 2.0.0), then user install, checking the download by hand (`sha256sum`, `gh attestation verify`), building from source last. New *Update and rollback* and *Uninstall*. *Upgrading from v1* becomes: run the command, switch when the test is good. Remove install and update from *Not there yet*. `CONTRIBUTING.md` gets the steps for a release. `TestCommandsAreDocumented` must pass.
- [ ] **Step 2: Look at it.** The update screen and the tool offer at 80×24 and 200×50, dark, light and `NO_COLOR=1`. Correct what is cut off or unclear.
- [ ] **Step 3:** Lint, `go vet ./...`, `go test -race ./...`, `go test -tags integration ./...`, `govulncheck`. Expected: all PASS, 0 issues. Push `v2`. Expected: CI green.
- [ ] **Step 4:** One fresh Opus reviewer at normal effort for the whole stage, with *Review Focus* verbatim; one fix pass; push; CI green.
- [ ] **Step 5: Ask the owner before each of these**, because they are public: pushing the tag `v2.0.0-beta.1`, which publishes the first beta, and changing the repository description, which still says "password-protected zip".
- [ ] **Step 6:** After the owner's yes to the tag: release workflow green, then the published command installs in a clean container, `gh release view` shows a pre-release, and `releases/latest` is still v1.0.2.

## Left for later stages

Replacing the root `install.sh` and removing `test.yml` of v1 (with 2.0.0). Docker, MongoDB, Redis, SQLite (stage 4). Extra destinations, before/after commands, restore tests, Telegram, email (stage 5). Signed releases beyond the GitHub attestation, and `.deb`, `.rpm` or Homebrew packages, are not planned.
