# Stage 5: copies, commands, restore tests, Telegram and email

**Goal:** keep copies in more places, run commands around a backup, prove that backups can be restored, and report by Telegram and email. Release 2.3.0.
**Spec:** [the v2 design](../specs/2026-12-31-snapback-v2-design.md), sections "Extra destinations", "Commands before and after", "Automatic restore test" and "Scheduling and notifications".
**Execution:** inline, one Opus review at the end. The owner approved this and the release beforehand (2027-01-01).

## Decisions

- `config.CurrentVersion` becomes 3. New in a job: more than one entry in `destinations` (the first is the main one),
  `copy_retention`, `commands`, `test`. New in a channel: `chat`, and `host`, `port`, `security`, `user`, `from`, `to`.
- A failed copy does not make the backup partial. The history names it, a message goes out, and the command ends with code 3.
- A failed copy is remembered in the state folder. The next run that reaches the destination fetches the backup from the main
  one and copies it, unless the rules of that destination would delete it anyway.
- Pinning applies to every destination of the job. Pruning by hand looks at each destination on its own.
- Commands run with `sh -c`, 10 minutes each unless the job says otherwise. Order: before, backup, after success or failure,
  always, message, prune. Their output goes only to the log, never into a message.
- Table and collection names are recorded inside the encrypted archive, not in the readable manifest.
- Restore test: `snapback restore-test JOB`, databases named `snapback_test_…`. Each name is written down before it is created,
  so that a test that was killed is cleaned up by the next one. Events of MySQL are left out, because they would run.
- Jobs with a key pair are tested during a backup run when a test is due, and get no cron line for it.
- Imported commands need a yes of their own: `--yes` is not enough, `--allow-commands` is.

## Tasks

1. Copies: config, engine (upload, retry, prune, pin, check), commands, interface.
2. Commands: config, engine, log, import, commands, interface.
3. Restore test: recorded tables, engine, schedule, history, doctor, commands, interface.
4. Telegram and email.
5. README, real-server and end-to-end tests, review, release.

## Review focus

- A copy that fails must not delete, hide or fail anything of the main destination.
- The "always" command after an interruption, a panic of the before command, or a time limit.
- A test must never touch a database it did not create, nor leave one behind.
- Secrets: the bot token in an address, the mail password, the output of commands.
