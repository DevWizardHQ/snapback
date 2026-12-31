# Upgrading from v1

v1 keeps running until you switch. Nothing it stored is deleted or changed.

## 1. Install v2 beside v1

Give it another name for now, or start it by its full path, because both programs are called `snapback`.

## 2. Import

```bash
sudo ./snapback import-v1
```

This reads v1's `config.conf`, makes a job called `main` with the same databases, files, storage, schedule and retention,
and tests it. The job is not enabled yet. Your ZIP password becomes the backup password. If v1 had none, you are asked to
save a new one, because v2 has no unencrypted backups.

If the settings are in an unusual place, use `--config FILE`.

## 3. Switch over

```bash
sudo ./snapback import-v1 --activate
```

After a good test, this enables the job, replaces v1's line in the crontab, and renames the old settings file to
`config.conf.v1`, readable by its owner only. If the test fails, v1 stays in charge.

Now put v2 in v1's place, usually `/usr/local/bin/snapback`, and run it from there once, so that cron finds it:

```bash
sudo install snapback /usr/local/bin/
sudo snapback schedule apply
```

## 4. Change your passwords

v1's settings file could be read by every user of the server. If others had access, change the database password, the
storage key and the backup password.

## Old ZIP files

They are listed with the new backups, and are never pruned automatically.

```bash
sudo snapback list main
sudo snapback restore main --backup backup_2025-12-04_070152.zip --db shop:shop_old
sudo snapback prune main --v1 backup_2025-12-04_070152.zip
```

## What changed

| v1 | v2 |
|---|---|
| Password-protected ZIP | age encryption, with a password or a key pair |
| One set of settings | Any number of jobs |
| Restore over the original | Restore under any name, or over the original with a safety copy |
| `snapback configure` | `snapback job add`, `snapback job edit` |
| `snapback cleanup` | `snapback prune` |
| `snapback cron` | `snapback job edit main --schedule "0 2 * * *"` |
| `snapback setup-rclone` | `snapback destination add` |

v1's own `snapback update` cannot install v2.
