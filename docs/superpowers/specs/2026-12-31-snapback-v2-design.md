# Snapback v2.0.0 Design

Status: approved by the owner on 2026-12-31.

Items marked **[call]** are the designer's decisions, open to correction. Everything else came from the owner.

## Intent

Snapback v1 is one bash file that backs up databases and files to S3. The owner uses it on their own and their
clients' servers and finds it incomplete, unfriendly, and unsafe with passwords. v2.0.0 is a full rewrite: a
terminal app that a person can install, set up, run, prune, restore and update without reading a manual.

Success looks like this:

- A new server goes from the install command to a first verified backup inside one guided flow.
- An ordinary Linux user on the server cannot read any password.
- A failed or missing backup is obvious, never reported as success.
- Restoring one database into a new database takes a few keystrokes.

### v1 defects v2 must not repeat

| Defect | Where in v1 `install.sh` |
|---|---|
| Config with DB and ZIP passwords is created world-readable (`644`) | every `cat > config.conf` |
| ZIP password on the command line, visible in `ps`; old weak ZIP encryption | `zip -P`, `unzip -P` |
| `snapback config` prints passwords | `do_config` |
| Weekly/monthly/yearly backups kept only if taken on Monday / the 1st / 1 January | `do_cleanup` |
| Size limit can delete the newest backup | `do_cleanup`, size loop |
| Restore handles one SQL file and never restores files | `do_restore` |
| File archive errors are hidden and reported as success | `_archive_files`, `\|\| true` |
| `init`, `configure` and `update` exit when no config exists | config detection at the top |
| Updates come from `main` with no checksum | `do_update` |

## Goals

1. Many backup jobs per server.
2. Interactive terminal UI for every operation, with the same operations available as plain commands.
3. Count-based retention: last, daily, weekly, monthly, yearly.
4. Restore of databases (same name, or a new database) and of files.
5. Credentials safe from other users on the server; backups encrypted by password or by an offline key.
6. Guided install, in-app update with rollback, import of v1 settings.
7. Databases: MySQL, MariaDB, PostgreSQL, MongoDB, Redis and SQLite, including ones running in Docker containers.
8. Copies in more than one place, automatic restore tests, commands before and after a backup, and Telegram and email
   notifications.
9. All project links and downloads move from `iqbalhasandev/snapback` to `DevWizardHQ/snapback`.

## Non-goals for 2.0.0

- Web dashboard, or managing several servers from one screen.
- Deduplicated or incremental backups; point-in-time database recovery.
- Windows servers.
- Databases beyond the six listed in the goals.
- Hiding stored credentials from root. Unattended backups need them, so root can always read them.

## Anti-goals

- Reporting success for a partial backup.
- Any path where automatic pruning removes the last good backup.
- Security theatre, such as encrypting the credentials file with a key stored beside it.

## Constraints

- Works fully over SSH, opens no network port, and runs unattended from a schedule.
- Linux amd64 and arm64 are the server targets. macOS builds exist so the owner can open and restore backups on a
  laptop. **[call]**
- Existing S3-compatible storage, existing v1 backups and existing `rclone` remotes keep working.
- UI text is English. **[call]**

## Approaches considered

| Approach | Trade-off | Outcome |
|---|---|---|
| Go rewrite, Bubble Tea UI | Best UI, testable logic, single binary, no secrets in arguments; most work, needs release builds | **Picked by the owner** |
| Keep bash, add `gum` | Least work; no live dashboard; jobs, retention and safe config are hard to test in bash | Rejected |
| Go UI over `restic` | Large storage savings; restic needs a password that can also read backups, so an offline key is impossible | Rejected |

The owner also accepted `age` files in place of ZIP for new backups.

Snapback calls each database's own dump and restore programs, and `rclone` for storage, as v1 does.

## Concepts

- **Destination:** an S3-compatible bucket and path, an SFTP server and path, or a local folder such as a mounted disk.
  Either entered in Snapback or an existing `rclone` remote name. Shared by any number of jobs.
- **Source:** one database server, container or SQLite file, with the chosen databases or all of them; or a set of file
  paths with excludes.
- **Job:** name, one or more sources, a main destination and any extra ones, schedule, encryption mode, retention,
  commands, restore test and notification settings. **[call]**
- **Backup:** one encrypted archive plus one small manifest, made by one run of one job.
- **Server identity:** at setup the user confirms a server name and Snapback adds a random short ID that never changes.
  Hostname changes and cloned names therefore cannot mix two servers' backups. A machine built from a clone of a
  configured server is offered a new identity when its machine ID differs. **[call]**

## Secrets

- Root install: `/etc/snapback/` is `0700`. `config.toml` holds settings; `secrets.toml` holds every credential.
  Both `0600`, owned by root. User install uses `~/.snapback/` with the same modes. **[call]**
- Files are created with those modes from the first byte. If modes are found looser, Snapback tightens them and
  says so.
- Secrets never appear in process arguments, logs, notifications, `config show` output or error text. Child programs
  receive them through `0600` temporary files or their environment.
- Temporary work directories are `0700` and removed on success, failure and interruption.
- A non-root user who runs a root install gets one clear line telling them to use `sudo`.
- v1 import warns that the old config may have been readable by other users and recommends changing those passwords.

## Encryption

Chosen per job. Both modes use the `age` format, so backups can be opened with the free `age` tool.

**Password mode (default).** Snapback offers a generated strong password or accepts one. It is stored in
`secrets.toml`, so scheduled backups and restores need no input. When the password changes, the previous ones stay in
`secrets.toml` so older backups remain restorable. Because losing the server also loses that file, the job cannot be
enabled until the user types the password back from where they saved it. **[call]**

**Offline key mode.** Snapback generates a key pair, stores only the public key, and shows the private key once. The
job cannot be enabled until the user proves they saved it by pasting the private key back. **[call]** The UI states
plainly that losing it makes the backups permanently unreadable. Restore asks for the key by paste or file path and
never writes it to disk. An existing public key can be supplied, so one key can serve many servers.

Unencrypted backups are not offered. **[call]**

## Memory

Added by the owner during stage 1: Snapback must use little memory and never leak it. Data is streamed, never held
whole. CI fails when backing up or restoring a 400 MB file takes more than 120 MB, rclone included, or when repeated
runs leave goroutines behind. The terminal UI, which stays open for long, is held to the same rule: under
40 MB when idle, and the same 120 MB while it backs up 400 MB. Measured: 8 to 13 MB idle, 53 MB during that backup.

## Backup

Archive: `<job>_<timestamp>_<short-id>.tar.zst.age`, containing `databases/<source>/<name>` dumps and
`files/<original path>`.
The path in the bucket is `<destination path>/<server name>-<server id>/<job>/`, so servers sharing a bucket never mix. **[call]**

Beside it is `<same name>.json`, the manifest: format version, Snapback version, server name and ID, job, time, result, size,
SHA-256, encryption mode, and the names and sizes of databases and top-level file paths. It is not encrypted and never
contains secrets. It lets the UI list and choose contents without decrypting anything. **[call]**

Steps: check tools, connections and free disk space; dump; archive; encrypt; upload; verify; upload the manifest; prune;
notify. An archive without a manifest is an incomplete upload: it is shown as such and never counted as a backup.

Rules:

- If some databases or paths fail, what succeeded is still uploaded and the run is **partial**. It notifies as a
  failure, names what is missing, and exits non-zero. If nothing succeeds the run is **failed** and uploads nothing.
- A partial backup is never "the last good backup" and fills no retention slot. It can be restored from. Partial backups
  older than 7 days are pruned once a newer complete backup exists. **[call]**
- Files that change or vanish while being read are warnings, listed in the result. **[call]**
- Verification compares size and, where storage supports it, a checksum. A "deep verify" action downloads a backup
  and checks its SHA-256. **[call]**
- One run at a time per server; an overlapping job waits its turn. **[call]**
- Prune never runs after a failed or partial backup.

### Extra destinations

The same archive is uploaded to each destination and verified there. If the main one succeeds and another fails, the
backup counts as good but the copy is shown and notified as failed, and is retried on the next run. Retention applies to
every destination by default and can be set per destination. Pruning a destination looks only at the backups actually
present there, so a broken copy never causes deletions elsewhere. Restore offers whichever destinations hold the backup.
**[call]**

### Commands before and after

A job can run a command before the backup, after success, after failure, and always at the end. A failing "before"
command stops the backup and counts as a failure. The "always" command runs even after an error or interruption, so a
site cannot be left in maintenance mode. Commands have a time limit, run as the user that owns the install, and their
output goes to the log. Because they run as root on a root install, only root can edit them, and importing a config shows
them for confirmation first. **[call]**

## Databases

| Database | Backup | Restore |
|---|---|---|
| MySQL, MariaDB, PostgreSQL | One dump per database | New or existing database |
| MongoDB | One dump per database | New or existing database |
| Redis | Snapshot of the whole instance | Whole instance only: Redis is stopped, its data file replaced, and started again after confirmation. Saving the snapshot to a file is always possible. Append-only persistence must be handled, or Redis ignores the restored snapshot |
| SQLite | Safe online copy of the file | New file, or over the existing one after a warning to stop the app |

"New database" therefore does not apply to Redis. A Redis server that Snapback cannot stop, such as a managed remote one,
can be backed up but only restored to a file. **[call]**

**Docker:** the UI lists running containers that look like a supported database. The dump and restore programs inside the
container are used, so versions match and no port needs exposing. The container is remembered by name, which survives
being recreated. Credentials found in the container's environment are offered, not taken silently. A stopped or missing
container is a failure. Secrets must not appear in the `docker` command's arguments. **[call]**

## Automatic restore test

Optional per job, off by default, with its own schedule (weekly suggested). **[call]**

- Snapback downloads the latest backup, checks and opens it, loads each database under a temporary name, confirms it has
  the tables or collections recorded in the manifest, then drops it. SQLite gets an integrity check, a Redis snapshot a
  file check, and file archives are read to the end.
- It loads into the job's own database server or a separate test server the user names. Temporary databases carry a
  reserved name prefix, and Snapback only ever drops ones it created.
- It is skipped with a warning when disk space is short. Failure notifies like a failed backup. The dashboard shows the
  last test and its date.
- Offline-key jobs cannot be opened on the server. For them the test loads the dump during a backup run, before it is
  encrypted, and the UI says the stored archive itself was not tested. A full test can be started by hand with the key.

## Retention

Per job: `last`, `daily`, `weekly`, `monthly`, `yearly`, each a count. New-job defaults: 3, 7, 4, 12, 3. **[call]**

- For daily, weekly, monthly and yearly, take the newest backup in each period, for the most recent N periods that
  have a backup. No special weekday or date is needed. Weeks start on Monday; times use the server's time zone.
- A backup is kept when any rule wants it. `0` turns a rule off. All zeros is invalid.
- Optional "keep everything from the last N days", which preserves the v1 behaviour on import. **[call]**
- Optional size limit, off for new jobs. When exceeded, the oldest backups go first, but never the newest `last`
  count (at least one); if still over, Snapback warns instead of deleting. **[call]**
- The newest successful backup is never pruned.
- A backup can be pinned, which exempts it from pruning. **[call]**
- Prune touches only backups with a manifest for that job. Unknown files and v1 ZIPs are never pruned automatically.

The prune screen shows the result before anything is deleted:

```
┌ Prune: shop ───────────────────────────────────────────┐
│ Last [3]  Daily [7]  Weekly [4]  Monthly [12]  Yearly [3]│
├────────────────────────────────────────────────────────┤
│ KEEP    2026-12-31 02:00   1.2G   last, daily, monthly │
│ KEEP    2026-12-30 02:00   1.2G   last, daily          │
│ DELETE  2026-12-19 02:00   1.1G   no rule keeps it     │
├────────────────────────────────────────────────────────┤
│ Keep 18 (21.4G) · Delete 6 (6.8G)    enter Prune  esc  │
└────────────────────────────────────────────────────────┘
```

Changing a number updates the list at once. `snapback prune <job> --dry-run` prints the same table.

## Restore

Flow: choose job, choose backup, choose contents, choose target, review, confirm, run, result.

- The archive's SHA-256 is checked before anything is changed.
- **Lost server:** any machine with Snapback can connect to a destination, browse every server and job found there from
  the manifests, and restore after the password or private key is entered. A replacement server can also adopt the old
  server's identity so its history and retention continue; the user confirms the old server is gone. **[call]**
- **Database rights:** restore uses the job's account when it has the needed rights. If not, Snapback asks for an admin
  account for this restore only and never stores it. **[call]**
- **New database:** Snapback creates it under the given name and refuses a name that exists.
- **Existing database:** the user types the database name to confirm. Snapback first makes a safety backup, then drops
  and recreates the database and loads the dump. If loading fails it restores the safety backup and reports both
  results. Connected clients are disconnected after a warning, and the database's owner, grants, encoding and collation
  are restored. **[call]**
- **Safety backups** stay on the server in a `0700` folder for 7 days, encrypted with a local key in `secrets.toml`, so
  automatic recovery works for offline-key jobs too. Root can open them, as it can the live database. If disk space is
  short the restore stops, unless the user explicitly chooses to continue without one. **[call]**
- Several databases can be restored at once, each with its own target.
- **Files:** to a chosen folder by default, or to the original location after confirmation. Any subset of paths.
  Existing files not in the backup are left alone. Ownership and modes are preserved when run as root. **[call]**
- **From a file:** a local archive can be restored without its manifest or job, including on another machine.
- v1 ZIPs are listed beside new backups and restored through the same flow using the v1 password.

## Terminal UI

`snapback` with no arguments opens the UI on a terminal and prints help otherwise.

```
┌ Snapback 2.0 ─────────────────── server-01 ┐
│ JOB          LAST BACKUP     NEXT    KEPT  │
│ ▸ shop       ✓ 02:00  1.2G   02:00   18    │
│   client-a   ✗ failed        03:00   11    │
├────────────────────────────────────────────┤
│ b Backup  r Restore  p Prune  n New job    │
│ s Settings  u Update  l Logs  q Quit       │
└────────────────────────────────────────────┘
```

Screens: dashboard, job detail with its backups, new/edit job form, backup progress, restore flow, prune preview,
destinations, notifications, logs, update, first-run setup.

- Forms validate as you go and test the database and storage connection before saving.
- Database names are picked from the server's real list, not typed.
- Schedules are picked as daily/weekly/monthly/every N hours with a time, or as a custom cron expression.
- Long work shows the current step, progress, and elapsed time.
- An overdue job (no success since its last scheduled time) is marked on the dashboard. **[call]**
- Everything works by keyboard; status always has a symbol or word as well as a colour; usable at 80×24.

## Commands

Every operation runs without the UI for scripts and schedules: `backup [job|--all]`, `list`, `download`, `restore`,
`prune`, `verify`, `test`, `job list|add|edit|remove`, `config show|export|import`, `update`, `rollback`, `version`,
`uninstall`. Non-zero exit on failure; `--json` on listing commands. v1 command names (`backup-db`, `backup-files`,
`cleanup`, `configure`, `cron`) keep working where a direct equivalent exists. **[call]**

`config export` leaves secrets out unless asked, and then writes a password-encrypted file. `uninstall` never deletes
remote backups and asks before deleting settings. **[call]**

## Scheduling and notifications

- Cron: `/etc/cron.d/snapback` for root, a marked block in the user's crontab otherwise. v1 used the current user's
  crontab even for root, so the upgrade removes its line from there. **[call]**
- Slack, Discord, generic webhook, Telegram, and email through an SMTP server the user enters. Failures always notify when a channel is set; success is optional per
  job.
- Logs go to `/var/log/snapback/` or `~/.snapback/logs/`, mode `0600`, with old logs rotated.

## Install, update, rollback

**Install:** one command, `curl -fsSL https://raw.githubusercontent.com/DevWizardHQ/snapback/main/install.sh | sudo bash`.
Until 2.0.0 the script lives in `scripts/install.sh` and is attached to each release; then it replaces the root
`install.sh`. The small script detects the system, downloads the matching release binary, checks its SHA-256, installs it, and opens
the setup screen when a terminal is available. Setup finds missing tools and offers to install them with the system's
package manager, showing the command first. It then walks through destination, first job, test and first backup.

Run without `sudo`, the same command makes a user install: binary in `~/bin`, settings in `~/.snapback`. **[call]**

**Update:** the update screen shows current version, new version and release notes, downloads with progress, checks the
SHA-256, runs the new binary's self-check, then replaces the old one atomically. The previous binary is kept, and
`snapback rollback` returns to it. Config changes made by an update are versioned and the previous config is kept, so
rollback stays possible. Each release says which settings format it writes: a new key in `config.toml` or `secrets.toml`
raises it. When the previous version is older than the present format, its own settings come back with it, and the
program says so first. Updates are never applied without the user asking. **[call]**

The checksum protects against a broken or altered download, not against a compromised GitHub account.

**Upgrading from v1:** the user runs the install command again. The installer finds v1, imports its settings as one
job, keeps v1 backups listed, tests the connections, and only then replaces the v1 cron line and command. Until that
switch v2 is installed beside v1 as `snapback-v2`, because both programs have the same name. If any step
fails, v1 stays in place and scheduled. The old config is kept as a `0600` copy. v1's own `snapback update` cannot
install v2: it fails safely and leaves v1 working, so the release notes and README give the install command.

The import maps v1 retention numbers to counts, the "keep all for N days" value to the matching optional rule, and the
v1 size limit to the new size limit; `last` is set to 3. Existing v1 ZIPs do not count toward that limit, so they cannot
push out new backups. A "v1 backups" screen shows their total size and deletes the ones the user selects. **[call]**

The ZIP password becomes the job's password. If v1 had none, Snapback generates one and the user must save it. When that
is needed and no terminal is available, the upgrade stops and v1 stays in charge. **[call]**

A v1 user install is upgraded as a user install by the same user. Running with `sudo` does not convert it: the installer
reports the user install it found and asks whether to continue with a separate root install. **[call]**

## Project move

The GitHub repository has already been transferred to `DevWizardHQ/snapback`; on 2026-12-31 the old raw and API URLs
still served it. Nobody may create a new `iqbalhasandev/snapback`, which would break those redirects.

Module path `github.com/DevWizardHQ/snapback`. README, installer, badges, changelog links and update checks all point
to `DevWizardHQ/snapback`. The funding file stays on the owner's personal account. **[call]** The README is rewritten
for v2.

## Testing

- Unit tests for retention (missed days, several backups a day, year boundaries, zeros, size limit, pins), config
  modes, secret redaction, v1 import and manifests.
- CI runs all six databases, directly and in containers, with S3-compatible, SFTP and local storage: back up, restore into a new database
  and over an existing one, compare the data, in both encryption modes.
- Partial runs, a failing extra destination, failing and interrupted commands, and restore tests are covered.
- CI covers install, v1 upgrade, update and rollback on Linux.
- A test checks that no secret appears in process arguments, logs or command output.

## Build order

One v2.0.0 release, five stages, each usable and tested before the next. Each stage gets its own plan. **[call]**

1. Core engine: config, secrets, jobs, both encryption modes, MySQL/MariaDB/PostgreSQL, files, S3, retention, restore,
   v1 import, commands.
2. Terminal UI for everything in stage 1.
3. Installer, update, rollback, release builds, README and links. First beta, for the owner's own servers.
4. More sources: Docker, MongoDB, Redis, SQLite.
5. Extra destinations, before/after commands, restore tests, Telegram and email. Then v2.0.0.

Betas are GitHub pre-releases. `main/install.sh` stays v1 until v2.0.0 ships, and betas use their own install link.

## Left to the builder

Package layout, how each dump tool is driven (checked against its current documentation), libraries beyond Bubble Tea and `age`, colours, exact key bindings beyond those shown, streaming or
staging of archives, exact dump options, release tooling, supported tool versions, log rotation numbers.
