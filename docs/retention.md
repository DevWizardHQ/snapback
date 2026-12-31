# Retention

Each job has five counts. The defaults are:

| Rule | Default | Keeps |
|---|---|---|
| `--last` | 3 | the newest backups, whatever their date |
| `--daily` | 7 | the newest backup of each of the last 7 days that have one |
| `--weekly` | 4 | the same for weeks, which start on Monday |
| `--monthly` | 12 | the same for months |
| `--yearly` | 3 | the same for years |

A backup is kept when **any** rule wants it. `0` turns a rule off; all of them cannot be 0. Days are counted in the
server's time zone.

```bash
sudo snapback job edit shop --daily 14 --monthly 6
sudo snapback prune shop --dry-run
```

The dry run shows each backup with the rules that keep it, and deletes nothing.

## Two more limits

- `--keep-all-days 7` keeps every backup of the last 7 days, whatever the counts say.
- `--max-size-mb 5000` deletes the oldest backups when the job uses more than that. It never deletes the newest `--last`
  ones; if they alone are too big, Snapback warns you.

## What is never deleted

- the newest complete backup;
- pinned backups: `snapback pin shop <id>`;
- files Snapback did not make, and v1 ZIP files. Delete those yourself with `snapback prune shop --v1 FILE`.

Pruning runs after each complete backup. It does not run after a failed or partial one. A partial backup fills no place in
the rules, and is deleted when it is older than 7 days and a newer complete one exists.
