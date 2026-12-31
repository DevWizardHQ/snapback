# Snapback

[![Go](https://github.com/DevWizardHQ/snapback/actions/workflows/go.yml/badge.svg)](https://github.com/DevWizardHQ/snapback/actions/workflows/go.yml)
[![Release](https://img.shields.io/github/v/release/DevWizardHQ/snapback)](https://github.com/DevWizardHQ/snapback/releases/latest)
[![License: MIT](https://img.shields.io/github/license/DevWizardHQ/snapback)](LICENSE.md)

**Encrypted backups of your databases and files, on storage you own, that you can really restore.**

Snapback runs on your server, dumps MySQL, MariaDB and PostgreSQL, adds the folders you choose, encrypts everything, and
uploads one file to any S3-compatible storage. One command brings it back: into a new database, over the old one, or on
a completely new server.

> [!IMPORTANT]
> This is **version 2**, a full rewrite that is still in development and has no stable release yet. The released version
> is [v1.0.2](https://github.com/DevWizardHQ/snapback/tree/v1.0.2). Do not trust v2 with your only backup yet.

## Why Snapback

- **Encrypted before it leaves the server.** Use a password, or a key pair whose private key never stays on the server.
- **No lock-in.** Backups are ordinary [age](https://age-encryption.org) files. You can open them without Snapback.
- **Restore is a first-class feature.** Restore under a new name, replace a database with an automatic safety copy, or
  recover from a lost server with only the storage keys and the password.
- **Retention that is easy to reason about.** Keep the last 3, 7 daily, 4 weekly, 12 monthly and 3 yearly, and preview
  exactly what would be deleted.
- **Honest results.** A backup that misses one database is marked *partial*, reported as a failure, and never replaces
  a complete one.
- **Many jobs, many servers, one bucket.** Every server has its own folder, so they never mix.
- **Secrets stay secret.** Settings are readable by their owner only, and no password appears in a command line, a log or
  a notification.

## Install

Snapback runs on Linux and macOS, on x86-64 and ARM64. It needs [rclone](https://rclone.org/install/) and the client
tools of your database (`mysqldump` and `mysql`, `mariadb-dump` and `mariadb`, or `pg_dump` and `psql`).

Until the first v2 release, build it yourself with [Go](https://go.dev/dl/):

```bash
git clone --branch v2 https://github.com/DevWizardHQ/snapback.git
cd snapback
go build ./cmd/snapback
sudo install snapback /usr/local/bin/
```

Run it as root to back up a whole server. Run it as an ordinary user to back up only what that user can read; settings
then live in `~/.snapback`.

## First backup in five steps

```bash
# 1. Name this server
sudo snapback server init web-1

# 2. Say where backups go; it asks for the secret key and tests the connection
sudo snapback destination add main --bucket my-backups --region eu-central-1 --access-key-id AKIAEXAMPLE

# 3. Say what to back up, and when; it asks for the database password
sudo snapback job add shop --type mysql --user backup --database shop --path /var/www/shop --schedule "0 2 * * *"

# 4. Run it once now
sudo snapback backup shop

# 5. See it
sudo snapback list shop
```

Step 3 shows a generated backup password and asks you to type it back from where you saved it. **Keep it somewhere away
from the server.** Without it, nobody can open the backups after the server is lost.

The [getting started guide](docs/getting-started.md) goes through each step.

## Restore

```bash
# Next to the original, under a new name
sudo snapback restore shop --db shop:shop_copy

# Over the original; Snapback keeps a safety copy of the present data for 7 days
sudo snapback restore shop --db shop --overwrite

# Files, into a folder of your choice
sudo snapback restore shop --files /var/www/shop --to /tmp/restored
```

On a new server, or without Snapback at all: see the [restore guide](docs/restore.md).

## Retention

```bash
sudo snapback job edit shop --last 3 --daily 7 --weekly 4 --monthly 12 --yearly 3
sudo snapback prune shop --dry-run
```

```text
KEEP    2026-12-31 02:00  1.2 GB  last, daily, weekly, monthly, yearly
KEEP    2026-12-30 02:00  1.2 GB  last, daily
DELETE  2026-12-19 02:00  1.1 GB  no rule keeps it
```

Old backups are pruned after every complete backup. Pin the ones you want to keep: `snapback pin shop <id>`. More in the
[retention guide](docs/retention.md).

## Coming from v1

```bash
sudo snapback import-v1              # copies the settings and tests them; v1 keeps running
sudo snapback import-v1 --activate   # after a good test, takes over the schedule
```

Your v1 ZIP files stay where they are and can still be restored. See [upgrading from v1](docs/upgrade-from-v1.md).

## Documentation

| Guide | What is in it |
|---|---|
| [Getting started](docs/getting-started.md) | From nothing to a first backup and a first restore |
| [Commands](docs/commands.md) | Every command and flag |
| [Restore](docs/restore.md) | New name, overwrite, files, lost server, without Snapback |
| [Retention](docs/retention.md) | How the rules work together |
| [Security](docs/security.md) | Passwords, keys, and what is not protected |
| [Upgrading from v1](docs/upgrade-from-v1.md) | Import, switch over, old ZIP files |

## Not there yet

Planned for v2.0.0, and not in this version: the terminal interface, one-line install, self-update, Docker, MongoDB,
Redis, SQLite, more than one destination per job, automatic restore tests, commands before and after a backup, and
Telegram and email notifications.

## Community

[Contributing](CONTRIBUTING.md) · [Code of conduct](CODE_OF_CONDUCT.md) · [Security](SECURITY.md) ·
[Changelog](CHANGELOG.md) · [Issues](https://github.com/DevWizardHQ/snapback/issues)

Released under the [MIT license](LICENSE.md) by [DevWizard](https://github.com/DevWizardHQ).
