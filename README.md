# Snapback

[![Go](https://github.com/DevWizardHQ/snapback/actions/workflows/go.yml/badge.svg)](https://github.com/DevWizardHQ/snapback/actions/workflows/go.yml)
[![Release](https://img.shields.io/github/v/release/DevWizardHQ/snapback)](https://github.com/DevWizardHQ/snapback/releases/latest)
[![License: MIT](https://img.shields.io/github/license/DevWizardHQ/snapback)](LICENSE.md)

**Encrypted backups of your databases and files, on storage you own, that you can really restore.**

Snapback runs on your server, dumps MySQL, MariaDB, PostgreSQL, MongoDB, Redis and SQLite, on the server itself or in
Docker, adds the folders you choose, encrypts everything, and uploads one file to any S3-compatible storage. One command
brings it back: into a new database, over the old one, or on a completely new server.

> [!NOTE]
> Version 2 is a full rewrite. If you use version 1, read [Upgrading from v1](#upgrading-from-v1): your old backups can still
> be restored, and version 1 keeps working until you switch.

## Why Snapback

- **Encrypted before it leaves the server.** Use a password, or a key pair whose private key never stays on the server.
- **No lock-in.** Backups are ordinary [age](https://age-encryption.org) files. You can open them without Snapback.
- **Restore is a first-class feature.** Restore under a new name, replace a database with an automatic safety copy, or
  recover from a lost server with only the storage keys and the password.
- **Retention that is easy to reason about.** Keep the last 3, 7 daily, 4 weekly, 12 monthly and 3 yearly, and preview
  exactly what would be deleted.
- **Honest results.** A backup that misses one database is marked *partial*, reported as a failure, and never replaces
  a complete one.
- **Small on your server.** Data is streamed, never loaded whole, so memory use does not grow with the size of a backup:
  about 20 MB for Snapback, plus about 60 MB for rclone while it is transferring. A password you choose yourself, instead of a generated one, takes 128 MB for a moment.
- **Many jobs, many servers, one bucket.** Every server has its own folder, so they never mix.
- **Secrets stay secret.** Settings are readable by their owner only, and no password appears in a command line, a log or
  a notification.

## Contents

[Install](#install) · [First backup](#first-backup) · [Restore](#restore) · [Databases](#databases) ·
[Retention](#retention) · [Security](#security) · [Commands](#commands) · [Update and rollback](#update-and-rollback) ·
[Upgrading from v1](#upgrading-from-v1)

## Install

Snapback runs on Linux and macOS, on x86-64 and ARM64. One command installs it, or puts a newer version in place of an
old one:

```bash
curl -fsSL https://github.com/DevWizardHQ/snapback/releases/latest/download/install.sh | sudo sh
```

It checks the download, puts one program in `/usr/local/bin`, and opens the setup. On systems where `sudo` does not look in
that folder, such as AlmaLinux, type `sudo /usr/local/bin/snapback` wherever this page says `sudo snapback`.

The setup shows what else the server needs, which is [rclone](https://rclone.org/install/) 1.57 or newer and the client of your database, and can install that
for you. It shows each command and asks before it runs one.

**For one user only,** leave out `sudo`. Snapback then goes to `~/bin`, keeps its settings in `~/.snapback`, and backs up
what that user can read.

**To read the script first,** download it, look at it, and run `sudo sh install.sh`. To install a certain
version, add it: `sudo sh install.sh 2.0.0`.

<details>
<summary><b>Install by hand</b></summary>

Download the archive for your system and `checksums.txt` from the
[releases](https://github.com/DevWizardHQ/snapback/releases) into an empty folder. Then:

```bash
sha256sum --check --ignore-missing checksums.txt                # on macOS: shasum -a 256 -c --ignore-missing checksums.txt
gh attestation verify snapback_*.tar.gz --repo DevWizardHQ/snapback   # optional: proves where the file was built
tar -xzf snapback_*.tar.gz snapback
sudo install snapback /usr/local/bin/
```

If Snapback 1 is in `/usr/local/bin`, use `sudo ./snapback self-install /usr/local/bin` as the last step. It leaves
version 1 alone until you [switch](#upgrading-from-v1).

</details>

<details>
<summary><b>Build it yourself</b></summary>

With [Go](https://go.dev/dl/). Such a program does not update itself.

```bash
git clone https://github.com/DevWizardHQ/snapback.git
cd snapback
go build ./cmd/snapback
sudo install snapback /usr/local/bin/
```

</details>

## First backup

```bash
sudo snapback
```

This opens the terminal interface. On a new server it asks for a name, your storage, what to back up and when, shows
the backup password once, and runs the first backup. Afterwards it opens with your jobs:

```
 Snapback 2.0 ──────────────────────────────────────── web-1-a1b2c3
   JOB       LAST BACKUP              NEXT            KEPT
 ▸ shop      ✓ today 02:00    1.2 GB  tomorrow 02:00  18
   client-a  ✗ failed 03:00           tomorrow 03:00  11

 enter Open  b Backup  r Restore  p Prune  e Edit  n New job  s Settings
 l Logs  u Update  q Quit
```

| Key | What it does |
|---|---|
| `↑` `↓` `enter` | Move and open |
| `b` `r` `p` `e` | Back up, restore, prune or edit the selected job |
| `n` `s` `l` `d` `u` | New job, settings, logs, doctor, update |
| `space` `v` `d` | Pin, verify or download a backup, in the list of a job |
| `esc` | Back, or stop what is running; it asks first |
| `q` | Quit |

The keys for each screen are always at the bottom. While something runs, you see each step:

```
 shop › Backup ─────────────────────────────────────── web-1-a1b2c3

   ✓ check
   ✓ dump      shop, blog
   ▸ upload    shop_2026-12-31T020000Z_a1b2c3.tar.zst.age
               ██████████████░░░░░░░░░░  58%   702 MB of 1.2 GB

   01:42

 esc Stop
```

Closing the terminal stops a running backup cleanly. A new backup password is shown like this, and the job starts only
after you typed it back:

```
 shop › Backup password ────────────────────────────── web-1-a1b2c3

  Backup password of job shop:

  k7Qm2x-Vb9TnR-hW4cZp-Ls8dYf

  Save it now, away from this server. If the server is lost, you
  need it to open the backups.

  │ Type or paste it back from where you saved it
  │ > ****

 enter Next  shift+tab Previous field  esc Back
```

**Keep the backup password somewhere away from the server.** Without it, nobody can open the backups after the server
is lost.

### With commands

Everything also works without the interface, for scripts and automation:

```bash
# 1. Name this server
sudo snapback server init web-1

# 2. Say where backups go; it asks for the secret key and tests the connection
sudo snapback destination add main --bucket my-backups --region eu-central-1 --access-key-id AKIAEXAMPLE

# 3. Say what to back up, and when; it asks for the database password
sudo snapback job add shop --type mysql --user backup --database shop --path /var/www/shop --schedule "0 2 * * *"

# 4. Run it once now, and look at it
sudo snapback backup shop
sudo snapback list shop

# 5. Hear about failures; it asks for the webhook address. Telegram and email work too
sudo snapback notify add ops --type slack
```

Step 3 shows a generated backup password and asks you to type it back from where you saved it.

- **Storage other than AWS:** add `--provider` and `--endpoint`, for example
  `--provider Cloudflare --endpoint https://ACCOUNT.r2.cloudflarestorage.com`. For an rclone remote you already have, use
  `--remote NAME --bucket BUCKET`.
- **What to back up:** `--type` is `mysql`, `mariadb` or `postgresql`. Repeat `--database`, or use `--all-databases`.
  `--path` can be repeated, works without a database, and takes `--exclude`.
- **When:** `--schedule` is a [cron expression](https://crontab.guru). Without it, the job runs only when you start it.

## Restore

A backup you have never restored is only a hope. Try it once: press `r` on a job in `sudo snapback`, choose a backup, and
keep the suggested new name. The original is not touched.

The same with commands:

```bash
# A database, next to the original, under a new name
sudo snapback restore shop --db shop:shop_copy

# Over the original
sudo snapback restore shop --db shop --overwrite

# Files, into another folder, or back in their place
sudo snapback restore shop --files /var/www/shop --to /tmp/restored
sudo snapback restore shop --files /var/www/shop --in-place
```

Without `--backup ID`, the newest complete backup is used. `--overwrite` asks you to type the database name, keeps an
encrypted copy of the present data for 7 days, and puts it back if the restore fails. If the job's database account may
not create databases, Snapback asks for an admin account, uses it for this restore only, and does not save it.

### The server is gone

On any machine with Snapback, with the storage keys and the backup password or private key: start `sudo snapback` and
choose *Restore from a server that is gone*. Or with commands:

```bash
sudo snapback destination add main --bucket my-backups --region eu-central-1 --access-key-id AKIAEXAMPLE
sudo snapback list --all-servers
sudo snapback restore shop --server web-1-a1b2c3 --db shop --db-type mysql --db-user root
```

If this machine takes the place of the old one, continue its backups with `snapback server adopt web-1-a1b2c3`. Do this
only when the old server is gone for good: two servers with one identity would delete each other's backups.

### Without Snapback

Download the `.tar.zst.age` file from your storage and use the free [age](https://github.com/FiloSottile/age) and
[zstd](https://github.com/facebook/zstd) tools:

```bash
age -d backup.tar.zst.age | zstd -d | tar -x              # password: age asks for it
age -d -i key.txt backup.tar.zst.age | zstd -d | tar -x   # private key, saved in key.txt
```

You get the dumps in `databases/` and your files in `files/`.

## Databases

| `--type` | What a backup is | Restore |
|---|---|---|
| `mysql`, `mariadb` | an SQL dump of each database, of one moment (InnoDB) | under any name |
| `postgresql` | an SQL dump of each database, with owners and rights | under any name |
| `mongodb` | a `mongodump` archive of each database | under any name |
| `redis` | one snapshot of the whole server; also for Valkey | replaces everything in the server |
| `sqlite` | a copy of each file, safe while programs use it | under any path |

Snapback uses the database's own programs, such as `mysqldump` or `mongodump`. When one is missing, it says so and offers
to install it on this server. Inside a container you install it yourself.

- **Docker:** choose *One in a Docker container*, or give `--container NAME`. The programs inside the container are used, so
  this server only needs `docker`. `--container-account` takes the user and password from the container's settings.
- **MongoDB** needs the [Database Tools](https://www.mongodb.com/try/download/database-tools) and
  [mongosh](https://www.mongodb.com/try/download/shell). For a cluster or Atlas give the whole address as the host, without the
  account: `--host "mongodb+srv://cluster0.example.net/"`. Collections are read one after the other, so writes made during
  the backup may be in one collection and not in another.
- **Redis** is stopped for a moment during a restore, and started again with the old data when something goes wrong.
  Snapback can do this for a container and, as root, for a systemd service on this server. For any other Redis, and for
  clusters, restore the snapshot to a file.
- **SQLite:** `--database` takes the full path of the file. Stop the programs that use it before you replace it.

```bash
sudo snapback job add shop --container shop-db --container-account --all-databases --schedule "0 2 * * *"
sudo snapback job add cache --type redis --schedule "0 3 * * *"
sudo snapback job add notes --type sqlite --database /srv/notes/data.db --schedule "0 4 * * *"

# The dump itself, without a server
sudo snapback restore cache --db redis --db-to /tmp/dump
```

## Retention

Each job has five counts. A backup is kept when **any** of them wants it, and `0` turns one off.

| Rule | Default | Keeps |
|---|---|---|
| `--last` | 3 | the newest backups, whatever their date |
| `--daily` | 7 | the newest backup of each of the last 7 days that have one |
| `--weekly` | 4 | the same for weeks, which start on Monday |
| `--monthly` | 12 | the same for months |
| `--yearly` | 3 | the same for years |

```bash
sudo snapback job edit shop --daily 14 --monthly 6
sudo snapback prune shop --dry-run
```

```text
KEEP    2026-12-31 02:00  1.2 GB  last, daily, weekly, monthly, yearly
KEEP    2026-12-30 02:00  1.2 GB  last, daily
DELETE  2026-12-19 02:00  1.1 GB  no rule keeps it
```

`--keep-all-days 7` also keeps every backup of the last 7 days. `--max-size-mb 5000` deletes the oldest ones above that
size, but never the newest `--last` ones.

Pruning runs after every complete backup, and never after a failed or partial one. The newest complete backup, pinned
backups (`snapback pin shop <id>`), v1 ZIP files and files Snapback did not make are never deleted by it.

### Copies in other places

A job can put each backup in more than one destination, so that you still have it when a storage account is lost:

```bash
sudo snapback job edit shop --destination main --destination offsite
sudo snapback job edit shop --retention-for offsite --daily 0 --weekly 0 --monthly 24
sudo snapback restore shop --destination offsite --db shop:shop_copy
```

The first one is the main destination. When it fails, the backup fails. When only a copy fails, the backup is good, you get
a message, the exit code is `3`, and the next backup brings the missing copies there. Each destination can have its own
counts, is pruned on its own, and a pinned backup is safe in all of them. A destination that you take out of the job
loses its own counts, so give them again with `--retention-for` when you add it back.

### Try backups by themselves

A backup is only worth something when it can be restored. Snapback can check that by itself, for example every Sunday:

```bash
sudo snapback job edit shop --test-schedule "0 5 * * 0"
sudo snapback restore-test shop    # or try it now
```

It takes the newest complete backup, opens it, loads each database under a name of its own that starts with
`snapback_test_`, looks whether every table is there, and removes it again. Your own databases are not changed. Files are
read to the end. A SQLite file and a Redis snapshot are checked without a server. The scheduled events of MySQL are left
out, so that none of them runs twice. When something is wrong you get a message, and the first screen and
`snapback doctor` show it. The test is skipped, and you are told, when there is not enough disk space for Snapback's own files, or where
a database server on the same machine or in a container keeps its data. The space of a server elsewhere cannot be seen.

A test takes about as much time and space as a restore, so choose a quiet hour: other backups on this server wait until it is done. MySQL also writes the loaded data to its binary log, when that is on. The database account needs the right to
make databases. To keep the work away from your own server, give the job another one:

```bash
sudo snapback job edit shop --test-type mysql --test-host test.internal --test-user snapback
```

This server cannot open the backups of a job with a **key pair**. Its databases are therefore tried from the same dumps
right after a backup, with the first backup that follows the time you chose. The backup still ends with exit code 0 when only that test fails, and you get a message. To test the stored backup itself, use
`snapback restore-test shop --key-file FILE` where you have the key.

### Commands around a backup

A job can run your own shell commands, for example to stop a program first or to tell a monitoring service:

```bash
sudo snapback job edit shop --run-before "systemctl stop shop-worker" --run-always "systemctl start shop-worker"
sudo snapback job edit shop --run-after-success "curl -fsS https://monitor.example.com/ping/shop"
```

| Command | Runs | When it fails |
|---|---|---|
| `--run-before` | before anything else | there is no backup, and the job counts as failed |
| `--run-after-success` | after a complete backup | the backup stays good, and you get a message |
| `--run-after-failure` | after a failed or partial one | you get a message |
| `--run-always` | last, whatever happened before | you get a message |

They run as the user of Snapback, which is root with `sudo`, and may take 10 minutes each (`--run-minutes`). Stopping a backup does not stop the commands after it, because they may start your programs again. They know
`SNAPBACK_JOB`, `SNAPBACK_SERVER`, `SNAPBACK_RESULT` and `SNAPBACK_ID`. What they print goes to `snapback logs`. An empty
text removes a command. Do not write passwords in them, because `config show` prints them, and do not start Snapback from
them. `config import` shows the commands of a file and asks before it takes them.

## Security

Every backup is encrypted on your server before it is uploaded. You choose how for each job:

| | Password (default) | Key pair (`--encryption key`) |
|---|---|---|
| On the server | the password | only the public key |
| Someone who breaks into the server | can open the backups | cannot open them |
| Restore on the same server | asks nothing | asks for the private key |
| You lose it, but the server lives | still works | the backups can never be opened |
| You lose it, and the server too | the backups can never be opened | the backups can never be opened |

Think of a key pair as a letter box: the public key is the slot, and anyone may put letters in. The private key is the
only thing that opens the box, and it is not on the server. Snapback shows it once and never saves it. To use one key for
many servers, make it on your own computer with `age-keygen -o snapback-key.txt` and give each job the `--public-key`.

- **Secrets** are kept in a file only its owner can read (`0600`). They are never given on a command line, and do not
  appear in logs, notifications, errors or `config show`.
- **Not encrypted:** a small `.json` file beside each backup, so that backups can be listed without a password. It holds
  the server and job name, dates, sizes, and the names of databases and top-level folders.
- **Not protected against:** whoever has root on the server, and whoever has your storage key and deletes the backups.
  Turn on versioning or object lock at your storage provider against the second.

Found a problem? See the [security policy](SECURITY.md).

## Commands

`snapback <command> --help` shows the same on your terminal. Secrets are never given on the command line: Snapback asks
for them, or reads them with `--NAME-file FILE` or `--NAME-stdin`.

<details>
<summary><b>Back up, list, prune</b></summary>

| Command | What it does |
|---|---|
| `snapback backup [job]` | Back up now. The job can be left out when there is only one. |
| `snapback list [job]` | List backups, unfinished uploads and v1 ZIP files. |
| `snapback download <job> <id> [folder]` | Save a backup, still encrypted, in a folder. |
| `snapback verify <job> <id>` | Download a backup and check it is intact. |
| `snapback pin <job> <id>` | Protect a backup from pruning. |
| `snapback unpin <job> <id>` | Let it be pruned again. |
| `snapback prune [job]` | Show and delete the backups no retention rule keeps. |
| `snapback restore [job]` | Restore databases and files. See [Restore](#restore). |
| `snapback restore-test <job> [id]` | Load a backup for a try and remove it again. `--key-file` for a job with a key pair, `--destination` for a copy. See [Try backups](#try-backups-by-themselves). |

| Flag | For | Meaning |
|---|---|---|
| `--all` | `backup` | Run every enabled job. |
| `--only db`, `--only files` | `backup` | Back up one kind only. The result counts as partial and never replaces a complete backup. |
| `--scheduled` | `backup` | Print errors only. Cron uses this. |
| `--json` | `list` | Print JSON. |
| `--all-servers` | `list` | List every server found in the destination. |
| `--server NAME-ID`, `--destination NAME` | `list`, `download`, `verify`, `restore` | Look at another server or destination. |
| `--destination NAME` | `prune` | Prune only this destination of the job. |
| `--dry-run` | `prune` | Only show what would be deleted. |
| `--v1 FILE` | `prune` | Delete this v1 ZIP instead. Can be repeated. |
| `--yes` | `prune`, `restore` and others | Do not ask. |

</details>

<details>
<summary><b>Restore flags</b></summary>

| Flag | Meaning |
|---|---|
| `--backup ID` | Which backup. Without it, the newest complete one. |
| `--db NAME`, `--db NAME:NEW_NAME` | Database to restore, optionally under a new name. Can be repeated. |
| `--overwrite` | Replace databases that exist. |
| `--files PATH` | File or folder, by its original path; `/` is everything. Can be repeated. |
| `--to FOLDER` or `--in-place` | Where the files go. |
| `--file FILE` | Restore from a local backup file. |
| `--password-file`, `--key-file` | Backup password or private key, when it is not saved on this server. |
| `--db-to FOLDER` | Write the databases as files into this folder. No server is needed or changed. |
| `--db-type`, `--db-host`, `--db-port`, `--db-socket`, `--db-user`, `--db-password-file`, `--db-container` | Restore into this database server instead of the job's own. The others need `--db-type`. |
| `--admin-user`, `--admin-password-file` | Database account for this restore only; never saved. |
| `--create-roles` | Create missing PostgreSQL roles, without login. |
| `--no-safety` | Do not keep a copy of a database before replacing it. |

</details>

<details>
<summary><b>Jobs</b></summary>

| Command | What it does |
|---|---|
| `snapback job list` | List jobs with their schedule and last run. |
| `snapback job add <name>` | Make a job. |
| `snapback job edit <name>` | Change a job. Only the flags you give are changed. |
| `snapback job enable <name>` | Let a job run. Asks for proof that you saved the password or key: `--password-file` or `--key-file` without a terminal. |
| `snapback job disable <name>` | Stop a job from running. |
| `snapback job remove <name>` | Remove a job. Its backups stay in storage. |

| Flag of `add` and `edit` | Meaning |
|---|---|
| `--type`, `--host`, `--port`, `--socket`, `--user` | The database server. The types are in [Databases](#databases). |
| `--container NAME`, `--container-account` | The Docker container it runs in, and use the user and password from the container's own settings. |
| `--password-file`, `--no-password` | Its password, or that it has none. |
| `--database NAME`, `--all-databases` | What to back up from it. |
| `--path`, `--exclude`, `--follow-symlinks` | Files to back up. |
| `--source NAME` | Which source the flags describe, when a job has several. A new name adds one. |
| `--remove-source NAME` | Remove a source (`edit` only). |
| `--destination NAME` | Where the backups go. Repeat it for [copies](#copies-in-other-places), the main destination first. |
| `--retention-for NAME` | The counts given are for the copies in this destination; `--same-retention` goes back to the main ones. |
| `--schedule "0 2 * * *"` | When to run. Empty means by hand only. |
| `--encryption password` or `--encryption key` | How backups are locked. |
| `--backup-password-file` | Your own backup password instead of a generated one. |
| `--new-password` | Make a new backup password (`edit` only). Older backups keep theirs. |
| `--public-key age1...` | Use a key pair you already have. |
| `--last`, `--daily`, `--weekly`, `--monthly`, `--yearly`, `--keep-all-days`, `--max-size-mb` | [Retention](#retention). |
| `--test-schedule "0 5 * * 0"` | When to [try a backup](#try-backups-by-themselves). Empty means by hand only. |
| `--test-type`, `--test-host`, `--test-port`, `--test-socket`, `--test-user`, `--test-container`, `--test-password-file` or `--test-password-stdin` | A separate server for these tests. |
| `--no-test-server` | Test on the servers the databases come from again. |
| `--run-before`, `--run-after-success`, `--run-after-failure`, `--run-always`, `--run-minutes` | [Commands](#commands-around-a-backup) around each backup. |
| `--notify-success` | Send a message after good backups too. |

</details>

<details>
<summary><b>Destinations and notifications</b></summary>

| Command | What it does |
|---|---|
| `snapback destination list` | List destinations. |
| `snapback destination add <name>` | Add or replace one, after testing it: `--bucket`, `--path`, and either `--access-key-id`, `--secret-key-file`, `--region`, `--provider`, `--endpoint`, or `--remote` for an rclone remote. |
| `snapback destination remove <name>` | Forget one. Its backups stay there. |
| `snapback notify list` | List channels. |
| `snapback notify add <name>` | Add one, after a test message. `--type slack`, `discord` or `webhook` with `--url-file`. |
| `… --type telegram` | With `--chat` and `--token-file`. Make a bot with @BotFather, then write to it or add it to your group. |
| `… --type email` | With `--host`, `--from` and `--to` (repeatable). `--user` and `--password-file` to sign in, `--security starttls` (default), `tls` or `none`, and `--port`. |
| `snapback notify remove <name>` | Remove one. |
| `snapback test [job]` | Check storage, databases and files. |

</details>

<details>
<summary><b>This server</b></summary>

| Command | What it does |
|---|---|
| `snapback server show` | Show the server's name and ID. |
| `snapback server init <name>` | Name the server. |
| `snapback server new-identity [name]` | Start a new backup folder. For a server copied from another one that still runs. |
| `snapback server keep-identity` | Keep the folder after moving to a new machine. |
| `snapback server adopt <name-id>` | Continue the backups of a server that is gone. |
| `snapback schedule apply` | Write the cron entries again. |
| `snapback doctor` | Look at everything a backup needs, and show how to fix what is wrong. Exit code 1 when a backup would fail or was missed. |
| `snapback logs` | Show the newest log lines; `--lines 200` for more. |
| `snapback version` | Print the version. |
| `snapback update` | Show what is new, ask, and install it. `--check` only shows it. See [Update and rollback](#update-and-rollback). |
| `snapback rollback` | Go back to the version from before the last update. |
| `snapback uninstall` | Remove the program and its schedule. `--delete-settings` also deletes settings, passwords, logs and local safety copies. Backups in storage always stay. |

</details>

<details>
<summary><b>Settings</b></summary>

| Command | What it does |
|---|---|
| `snapback config show` | Print the settings, without secrets. |
| `snapback config export <file>` | Save them in a file. `--with-secrets` adds passwords and keys, and encrypts the file with a password. |
| `snapback config import <file>` | Load such a file. `--allow-commands` accepts the [commands](#commands-around-a-backup) in it. |
| `snapback import-v1` | Take over the settings of v1: `--activate`, `--config FILE`, `--backup-password-file`. See [Upgrading from v1](#upgrading-from-v1). |

</details>

<details>
<summary><b>Exit codes and scripts</b></summary>

`0` complete, `1` failed, `2` the command was not used correctly, `3` partial backup, a copy that failed, or a skipped restore test.

Without a terminal Snapback never waits for an answer. It stops with exit code 2 and names the flag it needs.

</details>

<details>
<summary><b>Where things are</b></summary>

| | Root | Ordinary user |
|---|---|---|
| Settings | `/etc/snapback/config.toml` | `~/.snapback/config.toml` |
| Passwords and keys | `/etc/snapback/secrets.toml` | `~/.snapback/secrets.toml` |
| Log | `/var/log/snapback/snapback.log` | `~/.snapback/logs/snapback.log` |
| Safety copies, history, the version before the last update | `/var/lib/snapback` | `~/.snapback/state` |

Schedules are kept in `/etc/cron.d/snapback` for root where that folder exists, and in the crontab of the user otherwise.

</details>

## Update and rollback

Snapback looks once a day, while its interface is open, whether there is a newer version, and says so on the first screen.
Press `u` there to read what is new and to install it. It never updates itself without being asked. With commands:

```bash
sudo snapback update --check   # only show what is new
sudo snapback update
sudo snapback rollback         # go back to the version from before the last update
```

An update waits for a running backup. The new program is checked and tried before it replaces the old one; if it does not
work on this server, the old one stays. The old program and the settings of that moment are kept for `rollback`. When the
old version cannot read the present settings, its own come back too, and Snapback says so before it does that.

The first screen asks GitHub for the list of releases. Only the number of the installed version is sent.

### Uninstall

```bash
sudo snapback uninstall
```

This removes the program and its schedule. Settings and passwords stay, so a later install goes on where you stopped. To
delete them too, use `--delete-settings`, but **save the backup passwords first**. Backups in storage are never deleted.

## Upgrading from v1

`snapback update` of v1 cannot install v2. Use the [install command](#install) instead. While v1 is in charge, v2 is
installed beside it as `snapback-v2`, and v1 goes on making its backups.

1. The setup opens by itself. Choose *Take over from Snapback 1*. It copies the settings of v1 into a job called `main`,
   and tests it.
2. When the test is good, press `s` to switch. The new job takes over the schedule, and the command `snapback` starts v2.

Until you switch, nothing of v1 is changed. If a step of the switch fails, everything before it is taken back, and v1 stays
in charge. With commands:

```bash
sudo snapback-v2 import-v1              # copies the settings and tests them
sudo snapback-v2 import-v1 --activate   # tests again, and switches
```

Your ZIP password becomes the backup password; if you had none, you are asked for a new one. The old settings are kept in
`config.conf.v1`, and the old program in `/var/lib/snapback/v1`.

> [!WARNING]
> v1's settings file could be read by every user of the server. If others had access, change the database password, the
> storage key and the backup password.

Old ZIP files are listed with the new backups, and can be restored or deleted:

```bash
sudo snapback restore main --backup backup_2025-12-04_070152.zip --db shop:shop_old
sudo snapback prune main --v1 backup_2025-12-04_070152.zip
```

`backup-db`, `backup-files`, `cleanup` and `cron` still work and print their new name.

## Community

[Contributing](CONTRIBUTING.md) · [Code of conduct](CODE_OF_CONDUCT.md) · [Security](SECURITY.md) ·
[Changelog](CHANGELOG.md) · [Issues](https://github.com/DevWizardHQ/snapback/issues)

Released under the [MIT license](LICENSE.md) by [DevWizard](https://github.com/DevWizardHQ).
