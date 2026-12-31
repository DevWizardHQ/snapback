# Commands

`snapback <command> --help` shows the same on your terminal.

**Secrets are never given on the command line.** Where a command needs one, it asks without showing it. For scripts, each
secret has two flags: `--NAME-file FILE` reads it from a file, and `--NAME-stdin` reads it from standard input.

**Exit codes:** `0` complete, `1` failed, `2` the command was not used correctly, `3` partial backup.

Without a terminal Snapback never waits for an answer. It stops with exit code 2 and names the flag it needs.

## Backups

| Command | What it does |
|---|---|
| `snapback backup [job]` | Back up now. The job can be left out when there is only one. |
| `snapback list [job]` | List backups, unfinished uploads and v1 ZIP files. |
| `snapback download <job> <id> [folder]` | Save a backup, still encrypted, in a folder. |
| `snapback verify <job> <id>` | Download a backup and check it is intact. |
| `snapback pin <job> <id>` | Protect a backup from pruning. |
| `snapback unpin <job> <id>` | Let it be pruned again. |
| `snapback prune [job]` | Show and delete the backups no retention rule keeps. |
| `snapback restore [job]` | Restore databases and files. See the [restore guide](restore.md). |

| Flag | For | Meaning |
|---|---|---|
| `--all` | `backup` | Run every enabled job. |
| `--only db`, `--only files` | `backup` | Back up one kind only. The result counts as partial and never replaces a complete backup. |
| `--scheduled` | `backup` | Print errors only. Cron uses this. |
| `--json` | `list` | Print JSON. |
| `--all-servers` | `list` | List every server found in the destination. |
| `--server NAME-ID`, `--destination NAME` | `list`, `download`, `verify`, `restore` | Look at another server or destination. |
| `--dry-run` | `prune` | Only show what would be deleted. |
| `--v1 FILE` | `prune` | Delete this v1 ZIP instead. Can be repeated. |
| `--yes` | `prune`, `restore` and others | Do not ask. |

### Restore flags

| Flag | Meaning |
|---|---|
| `--backup ID` | Which backup. Without it, the newest complete one. |
| `--db NAME`, `--db NAME:NEW_NAME` | Database to restore, optionally under a new name. Can be repeated. |
| `--overwrite` | Replace databases that exist. |
| `--files PATH` | File or folder, by its original path; `/` is everything. Can be repeated. |
| `--to FOLDER` or `--in-place` | Where the files go. |
| `--file FILE` | Restore from a local backup file. |
| `--password-file`, `--key-file` | Backup password or private key, when it is not saved on this server. |
| `--db-type`, `--db-host`, `--db-port`, `--db-socket`, `--db-user`, `--db-password-file` | Restore into this database server instead of the job's own. |
| `--admin-user`, `--admin-password-file` | Database account for this restore only; never saved. |
| `--create-roles` | Create missing PostgreSQL roles, without login. |
| `--no-safety` | Do not keep a copy of a database before replacing it. |

## Jobs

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
| `--type`, `--host`, `--port`, `--socket`, `--user` | The database server. |
| `--password-file`, `--no-password` | Its password, or that it has none. |
| `--database NAME`, `--all-databases` | What to back up from it. |
| `--path`, `--exclude`, `--follow-symlinks` | Files to back up. |
| `--source NAME` | Which source the flags describe, when a job has several. A new name adds one. |
| `--remove-source NAME` | Remove a source (`edit` only). |
| `--destination NAME` | Where the backups go. |
| `--schedule "0 2 * * *"` | When to run. Empty means by hand only. |
| `--encryption password` or `--encryption key` | How backups are locked. |
| `--backup-password-file` | Your own backup password instead of a generated one. |
| `--new-password` | Make a new backup password (`edit` only). Older backups keep theirs. |
| `--public-key age1...` | Use a key pair you already have. |
| `--last`, `--daily`, `--weekly`, `--monthly`, `--yearly`, `--keep-all-days`, `--max-size-mb` | [Retention](retention.md). |
| `--notify-success` | Send a message after good backups too. |

## Destinations and notifications

| Command | What it does |
|---|---|
| `snapback destination list` | List destinations. |
| `snapback destination add <name>` | Add or replace one, after testing it: `--bucket`, `--path`, and either `--access-key-id`, `--secret-key-file`, `--region`, `--provider`, `--endpoint`, or `--remote` for an rclone remote. |
| `snapback destination remove <name>` | Forget one. Its backups stay there. |
| `snapback notify list` | List channels. |
| `snapback notify add <name>` | Add one, after a test message: `--type slack`, `discord` or `webhook`, and `--url-file`. |
| `snapback notify remove <name>` | Remove one. |
| `snapback test [job]` | Check storage, databases and files. |

## This server

| Command | What it does |
|---|---|
| `snapback server show` | Show the server's name and ID. |
| `snapback server init <name>` | Name the server. |
| `snapback server new-identity [name]` | Start a new backup folder. For a server copied from another one that still runs. |
| `snapback server keep-identity` | Keep the folder after moving to a new machine. |
| `snapback server adopt <name-id>` | Continue the backups of a server that is gone. |
| `snapback schedule apply` | Write the cron entries again. |
| `snapback logs` | Show the newest log lines; `--lines 200` for more. |
| `snapback version` | Print the version. |

## Settings

| Command | What it does |
|---|---|
| `snapback config show` | Print the settings, without secrets. |
| `snapback config export <file>` | Save them in a file. `--with-secrets` adds passwords and keys, and encrypts the file with a password. |
| `snapback config import <file>` | Load such a file. |
| `snapback import-v1` | Take over the settings of v1: `--activate`, `--config FILE`, `--backup-password-file`. See [upgrading](upgrade-from-v1.md). |

## Names from v1

`backup-db`, `backup-files`, `cleanup` and `cron` still work and print their new name. `configure` points to `job add`.
