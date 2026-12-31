# Contributing to Snapback

Bug reports, ideas and pull requests are welcome. For a larger change, please open an issue first, so we can agree on it
before you spend time on it. Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

## Set up

You need the Go version named in `go.mod`. rclone, age and zstd are needed for the end-to-end tests.

```bash
git clone https://github.com/DevWizardHQ/snapback.git
cd snapback
go build ./cmd/snapback
go test ./...
```

## Tests against real databases

The integration tests run only for the servers you name. Use throwaway servers: the tests create and drop databases.

```bash
export SNAPBACK_TEST_MARIADB='mariadb://root:password@127.0.0.1:3306'
export SNAPBACK_TEST_MYSQL='mysql://root:password@127.0.0.1:3306'
export SNAPBACK_TEST_POSTGRES='postgresql://postgres:password@127.0.0.1:5432'
export SNAPBACK_TEST_S3='http://user:password@127.0.0.1:9000'
go test -tags integration ./internal/dbdump ./internal/storage ./test/...
```

Without `SNAPBACK_TEST_S3` the end-to-end tests keep their backups in a local folder.

`go test -tags integration ./test/install` tests the install script. On Linux with Docker, `test/install/run.sh debian:12`
installs, updates, rolls back and uninstalls Snapback in a container.

## Where things are

| Folder | What it does |
|---|---|
| `cmd/snapback` | Starts the program |
| `internal/cli` | Commands, prompts and output; no backup logic |
| `internal/engine` | Backup, restore, prune, verify |
| `internal/dbdump` | MySQL, MariaDB and PostgreSQL |
| `internal/archive`, `internal/crypt` | The archive format and its encryption |
| `internal/storage` | Destinations, through rclone |
| `internal/retention` | Decides which backups to keep |
| `internal/update` | Finds, checks and swaps releases |
| `internal/manage` | The rules for changing settings, shared by commands and interface |
| `internal/ui` | The terminal interface |
| `internal/v1` | Reads v1 settings and ZIP files |
| `install.sh` | The install command |
| `test/e2e` | Drives the built program |
| `test/install` | Installs and updates it on real distributions |

## Pull requests

- Write a test that fails without your change.
- Never put a secret in a command's arguments, a log line, an error text or a notification.
- Run `gofmt`, `go vet ./...` and `golangci-lint run`.
- Start commit messages with `feat:`, `fix:`, `docs:`, `test:` or `chore:`. The release notes are made from them.

## Making a release

For maintainers. If the change adds a key to `config.toml` or
`secrets.toml`, `config.CurrentVersion` must be one higher than in the last release; `snapback rollback` depends on it.

Push a tag, and the [Release workflow](.github/workflows/release.yml) runs every test, builds the
programs, publishes the GitHub release with checksums, and adds the notes to `CHANGELOG.md`.

```bash
git tag -a v2.0.0 --cleanup=whitespace -F notes.md   # the version, an empty line, then what opens the release notes
git push origin v2.0.0
```

- A tag with a dash, such as `v2.0.0-beta.1`, becomes a pre-release. It does not touch the changelog, and v1 does not
  offer it as an update.
- A tag without a dash must point at a commit on `main`.
- `CHANGELOG.md` is filled from the release notes, so there is no need to edit it by hand.
