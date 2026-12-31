# Changelog

All notable changes to Snapback will be documented in this file.

## v2.3.0 - 2026-12-31

Copies in more places, backups that prove themselves, and more ways to hear about failures.

- **More than one destination per job:** every backup is copied to each extra destination, and each can keep backups by
  its own rules. When a copy fails, you are told, and the backup itself is kept.
- **Automatic restore tests:** on a schedule, the newest backup is loaded into databases of its own, checked and removed
  again, on the same server or on one only for tests. Start one yourself with `snapback restore-test JOB`.
- **Commands before and after a backup,** and one for when it fails.
- **Telegram and email notifications,** next to Slack, Discord and webhooks.
- `snapback doctor` and the first screen also show failed copies and restore tests.

**Also fixed:** restoring a MySQL or MariaDB backup under a new name could change the character set of the original database
for a moment, or fail when the original was gone, when that database had routines or triggers older than its present
character set. Tables and data were not touched. This was so in 2.0 to 2.2.

An older version cannot read the settings after this version has saved them. `snapback rollback` puts them back too.

### Changelog

#### Features

* 3363a6e: feat: keep copies of a backup in other destinations (@iqbalhasandev)
* a501379: feat: run commands before and after a backup (@iqbalhasandev)
* bbbbd17: feat: test by itself whether backups can be restored (@iqbalhasandev)
* 02f78f8: feat: send notifications to Telegram and by email (@iqbalhasandev)

#### Fixes

* 23c0551: fix: keep restore tests and copies away from the live data (@iqbalhasandev)

#### Other changes

* 5dc30bd: wip: copies in other destinations (@iqbalhasandev)

## v2.2.0 - 2026-12-31

Back up more kinds of databases.

- **Docker:** back up and restore databases that run in containers. Choose the container in the interface, or use
  `--container NAME`; `--container-account` takes the account from the container's settings.
- **MongoDB:** each database is saved with `mongodump`, and can be restored under a new name.
- **Redis and Valkey:** one snapshot of the whole server. A restore stops Redis for a moment and puts the old data back
  when something goes wrong.
- **SQLite:** a consistent copy of each file, also while programs write to it.
- `restore --db-to FOLDER` writes a database as a file, without a server.
- `restore` now names the server it writes to, and refuses `--db-host` and the like without `--db-type`. Before, those
  were ignored and the job's own server was used.
- `job edit` no longer turns one kind of database source into another without `--source`.
- The update check also works when the GitHub API limit of your address is used up.

An older version cannot read the settings after this version has saved them. `snapback rollback` puts them back too.

### Changelog

#### Features

* 5788e0c: feat: back up MongoDB, Redis, SQLite and databases in Docker containers (@iqbalhasandev)

#### Fixes

* e2ff389: fix: keep restores and edits away from the wrong database (@iqbalhasandev)

## v2.1.0 - 2026-12-31

**New: `snapback doctor`.** It looks at everything a backup needs and shows the command that fixes each problem. In the interface, press `d`.

It checks:

- the settings, and that only their owner can read them
- rclone, cron and the database programs
- that cron starts what the settings say
- backups that failed or were missed, and jobs that are disabled
- the connection to storage and databases, and the files to back up
- free disk space, also of the work folder
- whether a newer version exists

The exit code is 1 when something is wrong, so a monitor can run it.

### Changelog

#### Features

* 6fff5dd: feat: doctor finds what is wrong with a server's backups (@iqbalhasandev)

#### Fixes

* 9c740c4: fix: doctor gives no false alarms during long runs, for disabled jobs and for chosen parts (@iqbalhasandev)

## v2.0.1 - 2026-12-31

On a very busy server, Snapback no longer says that rclone has to be installed again when it only answers slowly.

### Changelog

#### Fixes

* d0cf238: fix: do not report rclone as missing on a busy server (@iqbalhasandev)

## v2.0.0 - 2026-12-31

Snapback 2 is a full rewrite as one small program, with a terminal interface.

- **Encrypted backups** of MySQL, MariaDB, PostgreSQL and folders, on any S3-compatible storage. They are ordinary [age](https://age-encryption.org) files, which you can open without Snapback.
- **Restore** under a new name, over the old database with an automatic safety copy, or on a completely new server.
- **Retention** by last, daily, weekly, monthly and yearly counts, with a preview of what would be deleted.
- **Settings only their owner can read.** No password appears in a command line, a log or a notification.
- **Install, update, rollback and uninstall** with one command each.

### Coming from version 1

Run the install command below. Version 2 is installed beside version 1, which goes on making its backups until you switch. Old ZIP backups can still be listed and restored. The settings file of version 1 could be read by every user of the server; if others had access, change the passwords in it.

### Changelog

#### Features

* e0184c1: feat: start v2 Go module with paths and runner (@iqbalhasandev)
* a3b1fb5: feat: add config and secrets store with age encryption (@iqbalhasandev)
* b358b0f: feat: add encrypted archive format (@iqbalhasandev)
* 38aae20: feat: add manifests and rclone storage (@iqbalhasandev)
* 9037878: feat: add count-based retention (@iqbalhasandev)
* b0435dc: feat: add MySQL, MariaDB and PostgreSQL drivers (@iqbalhasandev)
* 0e39a24: feat: add run state, notifications and scheduling (@iqbalhasandev)
* a4f740f: feat: add backup engine (@iqbalhasandev)
* 46915a0: feat: add backup catalog, prune and verify (@iqbalhasandev)
* ec106f5: feat: add restore engine with safety backups (@iqbalhasandev)
* 1da32a8: feat: import v1 settings and restore v1 backups (@iqbalhasandev)
* b7e4f97: feat: add snapback commands (@iqbalhasandev)
* d47fdca: feat: job status overview and prune preview without repeated listing (@iqbalhasandev)
* 9f92577: feat: terminal UI shell (@iqbalhasandev)
* 3e89f3d: feat: dashboard and backup progress in the UI (@iqbalhasandev)
* 0576199: feat: destinations and notifications in the UI (@iqbalhasandev)
* 35f56df: feat: create and change jobs in the UI (@iqbalhasandev)
* e1a1299: feat: job screen (@iqbalhasandev)
* cc86275: feat: prune screen with live preview (@iqbalhasandev)
* 0d181e5: feat: restore flow (@iqbalhasandev)
* 25bfa0b: feat: first-run setup, v1 takeover and logs in the UI (@iqbalhasandev)
* bd0b90b: feat: terminal UI proven end to end (@iqbalhasandev)
* 9b83171: feat: find newer releases (@iqbalhasandev)
* efd0c3a: feat: download, check and swap releases, with rollback (@iqbalhasandev)
* 1be3e13: feat: update, rollback and uninstall commands (@iqbalhasandev)
* 513bc32: feat: update screen and daily notice (@iqbalhasandev)
* 1eb2132: feat: install missing tools from the setup (@iqbalhasandev)
* 3d44ee5: feat: take over from v1 without a gap (@iqbalhasandev)
* c9e93b7: feat: one-line install (@iqbalhasandev)

#### Fixes

* 54fae86: fix: keep memory low while locking and opening backups (@iqbalhasandev)
* 9d15ef4: fix: close the findings of the stage 1 review (@iqbalhasandev)
* 56665a1: fix: close the findings of the stage 2 review (@iqbalhasandev)
* e694c50: fix: close the small findings of stage 2 (@iqbalhasandev)
* f950c20: fix: schedule, separate installs and waiting, found in review (@iqbalhasandev)
* 28ba959: fix: name the right command for a rollback, limit wget (@iqbalhasandev)

#### Other changes

* 8aa773a: refactor: move the rules for changing settings out of the command line (@iqbalhasandev)

## v1.0.2 - 2025-12-06

### What changes we made

- [Bump version to 1.0.2 and update version display formatting in installer](https://github.com/DevWizardHQ/snapback/commit/03756a92bddb3342b5122edc9341864282989495)

**Full Changelog**: https://github.com/DevWizardHQ/snapback/compare/v1.0.1...v1.0.2

## v1.0.1 - 2025-12-06

### What changes we made

- [Fix: Use single quotes for password fields in config file to prevent shell expansion](https://github.com/DevWizardHQ/snapback/commit/11e0d42002a41fff98b31ec08f33429bad323dec)

**Full Changelog**: https://github.com/DevWizardHQ/snapback/compare/V1.0.0...v1.0.1

## \[1.0.0\] - 2025-12-04

### Added

- **Single ZIP backup structure** - Creates one ZIP with `Databases/` and `Files/` folders
- **Multi-database support** - Backup multiple databases in one archive
- **Auto-discover all databases** - Use `DB_MULTIPLE="*"` to backup all databases
- **Interactive configure wizard** - `snapback configure` for easy setup
- **S3-compatible storage support** - AWS, DigitalOcean Spaces, Minio, etc.
- **Password-protected ZIP** - Encrypt backups with ZIP password
- **Upload verification** - Verify file integrity after upload
- **Smart retention policy** - Daily, weekly, monthly, yearly retention
- **Webhook notifications** - Slack, Discord, or custom webhook support
- **MySQL/MariaDB support** - With auto-detection of supported options
- **PostgreSQL support** - Full pg_dump integration
- **Cron scheduling** - Easy cron setup with custom schedules
- **Self-update** - `snapback update` to get latest version

### Fixed

- MySQL credentials now use temp file (macOS compatible)
- mysqldump options auto-detect (`--events`, `--set-gtid-purged`, `--no-tablespaces`)
- `no_check_bucket=true` for S3-compatible providers (DigitalOcean, Minio)
- `check_deps` exit code bug causing silent script termination
- Human-readable file sizes cross-platform support

### Security

- Database passwords not visible in process list
- Credentials stored in temp files with 600 permissions
- Temp files cleaned up on exit
