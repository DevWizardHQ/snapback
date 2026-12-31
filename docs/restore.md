# Restoring

Find the backup first. Without `--backup`, Snapback uses the newest complete one.

```bash
sudo snapback list shop
```

## A database, under a new name

The original is not touched, and a name that exists is refused.

```bash
sudo snapback restore shop --db shop:shop_copy
```

## Over an existing database

```bash
sudo snapback restore shop --db shop --overwrite
```

Snapback asks you to type the name of the database. It then saves a copy of the present data on this server, disconnects
the users, and replaces the database. If the restore fails, the copy is put back. The copy is encrypted and kept for 7
days, and its place is printed; restore it with `--file`.

If the job's database account may not create databases, Snapback asks for an admin account. It uses it for this restore
and does not save it. In a script, use `--admin-user` and `--admin-password-file`.

## Files

```bash
sudo snapback restore shop --files /var/www/shop/uploads --to /tmp/restored
sudo snapback restore shop --files / --in-place
```

`--in-place` replaces files with the same name and leaves the others alone.

## The server is gone

On any machine with Snapback, you need the storage keys and the backup password or private key.

```bash
sudo snapback destination add main --bucket my-backups --region eu-central-1 --access-key-id AKIAEXAMPLE
sudo snapback list --all-servers
sudo snapback restore shop --server web-1-a1b2c3 --db shop:shop --db-type mysql --db-user root
```

It asks for the backup password or key, and for the database password. If this machine takes the place of the old one,
let it continue the same backups:

```bash
sudo snapback server adopt web-1-a1b2c3
```

Do this only when the old server is gone for good. Two servers with one identity would delete each other's backups.

## Without Snapback

A backup is a tar archive, compressed with zstd and encrypted with age. Download the `.tar.zst.age` file from your
storage, then use the free [age](https://github.com/FiloSottile/age) and [zstd](https://github.com/facebook/zstd) tools:

```bash
# Password: age asks for it
age -d backup.tar.zst.age | zstd -d | tar -x

# Private key, saved in key.txt
age -d -i key.txt backup.tar.zst.age | zstd -d | tar -x
```

You get `databases/<source>/<name>` with SQL dumps and `files/` with the original paths. Load a dump with `mysql` or `psql`.
