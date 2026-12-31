# Getting started

This takes you from an empty server to a backup you have restored once. Commands are shown for root; leave out `sudo` to
run as an ordinary user. Version 2 is still in development: keep your present backups running beside it.

## 1. Before you start

You need:

- Snapback, [rclone](https://rclone.org/install/), and the client tools of your database;
- a bucket on S3-compatible storage, with an access key that may list, read, write and delete in it;
- a database account that may read what you want to back up.

## 2. Name the server

```bash
sudo snapback server init web-1
```

Snapback adds a short random ID, such as `web-1-a1b2c3`. That is the server's folder in the bucket, so servers that share
a bucket never touch each other's backups.

## 3. Add a destination

```bash
sudo snapback destination add main --bucket my-backups --region eu-central-1 --access-key-id AKIAEXAMPLE
```

It asks for the secret key without showing it, tests the storage, and saves only if the test passes. For storage other
than AWS, add `--provider` and `--endpoint`:

```bash
sudo snapback destination add main --provider Cloudflare --endpoint https://ACCOUNT.r2.cloudflarestorage.com \
  --bucket my-backups --access-key-id EXAMPLE
```

If you already have an rclone remote, use it with `--remote NAME --bucket BUCKET`.

## 4. Add a job

```bash
sudo snapback job add shop --type mysql --user backup --database shop --path /var/www/shop \
  --exclude node_modules --schedule "0 2 * * *"
```

- `--type` is `mysql`, `mariadb` or `postgresql`. Repeat `--database` for more, or use `--all-databases`.
- `--path` can be repeated, and can be used without a database.
- `--schedule` is a [cron expression](https://crontab.guru). Without it, the job runs only when you start it.

Snapback now shows a backup password and asks you to type it back from where you saved it. Until you do, the job is saved
but does not run; finish later with `snapback job enable shop`. For a key that does not stay on the server, add
`--encryption key`. [Security](security.md) explains the difference.

## 5. Back up

```bash
sudo snapback test shop
sudo snapback backup shop
sudo snapback list shop
```

## 6. Restore it once

A backup you have never restored is only a hope. This does not touch the original:

```bash
sudo snapback restore shop --db shop:shop_test
```

Look at `shop_test`, then drop it.

## 7. Get told about failures

```bash
sudo snapback notify add ops --type slack
```

It asks for the webhook address and sends a test message. `discord` and `webhook` work too. You are told about failed and
partial backups; add `--notify-success` to a job to hear about good ones as well.

## Where things are

| | Root | Ordinary user |
|---|---|---|
| Settings | `/etc/snapback/config.toml` | `~/.snapback/config.toml` |
| Passwords and keys | `/etc/snapback/secrets.toml` | `~/.snapback/secrets.toml` |
| Log | `/var/log/snapback/snapback.log` | `~/.snapback/logs/snapback.log` |
| Safety copies, history | `/var/lib/snapback` | `~/.snapback/state` |

Schedules are kept in the crontab of the user that runs Snapback.
