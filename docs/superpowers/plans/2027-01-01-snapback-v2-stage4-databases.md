# Stage 4: Docker, MongoDB, Redis, SQLite

**Goal:** back up and restore MongoDB, Redis and SQLite, and any database server that runs in a Docker container. Release 2.2.0.
**Spec:** [the v2 design](../specs/2026-12-31-snapback-v2-design.md), sections "Databases" and "Docker".
**Execution:** inline, one Opus review at the end. The owner approved this and the release beforehand (2027-01-01).

## Decisions

- A source gets one new key, `container`. `config.CurrentVersion` becomes 2.
- In a container, programs run with `docker exec`. Environment values pass by name only (`-e NAME`), and files with secrets pass
  as a here-document on descriptor 3, so no secret is in an argument or stays on the container's disk.
- SQLite: `databases` holds full paths of database files. The copy is made by `sqlite3 .backup`. Owner and mode are kept.
- MongoDB: `mongodump`/`mongorestore --archive`, one per database, and `mongosh` for the rest. The connection is one URI, given
  in a config file or the environment. `host` may be a whole `mongodb://` or `mongodb+srv://` address.
- Redis (and Valkey): one item named `redis`, from `redis-cli --rdb -`. Its checksum is verified while it streams. Restore stops
  Redis (its container, or its systemd service on this server), replaces the data and starts it. With append-only persistence
  the snapshot becomes the base file, for the layouts before and since Redis 7. Otherwise it can only be saved to a file.
- Any database can be restored to a file instead of a server: `--db-to FOLDER`.
- Manifest items get `type`, so a restore knows the kind before the download.

## Tasks

1. `internal/dbdump`: tools that run here or in a container; container discovery.
2. SQLite driver. 3. MongoDB driver. 4. Redis driver.
5. Config, engine (container, known names, restore to a file), manifest type.
6. Commands: `--container`, `--container-account`, `--db-container`, `--db-to`. Missing programs. Doctor.
7. Interface: containers and new kinds in the job form and in restore.
8. CI: MongoDB, Redis 6/7/8 with and without AOF, Valkey, SQLite, every kind in a container.
9. README, review, release.

## Review focus

- Redis that starts empty because an append-only file won over the snapshot.
- A container that is stopped, recreated, or removed when it stops (`--rm`).
- A database file that is not SQLite, is a link, or is in use.
- A secret with quotes, spaces or percent signs in a URI, a file or the environment.
