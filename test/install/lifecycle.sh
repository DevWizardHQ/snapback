#!/bin/sh
# Runs as root in an empty container: install, use, update, go back, uninstall.
set -eu

server=http://127.0.0.1:8099
bin=/usr/local/bin/snapback
export PATH="$PATH:/usr/local/bin" DEBIAN_FRONTEND=noninteractive

die() {
  echo "FAILED: $*" >&2
  exit 1
}

step() { echo "== $*"; }

packages() {
  if command -v apt-get >/dev/null; then
    apt-get update -qq && apt-get install -y -qq "$@" >/dev/null
  elif command -v dnf >/dev/null; then
    dnf install -y -q "$@"
  else
    apk add -q "$@"
  fi
}

get() {
  if command -v curl >/dev/null; then curl -fsSL "$server/install.sh"; else wget -qO- "$server/install.sh"; fi
}

install_snapback() {
  step "install $1"
  get | sh -s -- "$1" >/tmp/out 2>&1 || { cat /tmp/out; die "the install script"; }
  cat /tmp/out
}

# Runs the commands that Snapback offers, until nothing is missing.
tools() {
  step "tools $*"
  for _ in 1 2; do
    "$program" missing-tools "$@" >/tmp/missing
    cat /tmp/missing
    [ -s /tmp/missing ] || return 0
    sed -n 's/.*Install it with: //p' /tmp/missing >/tmp/commands
    while read -r command; do sh -c "$command" </dev/null; done </tmp/commands
  done
  "$program" missing-tools "$@" >/tmp/missing
  [ ! -s /tmp/missing ] || die "still missing: $(cat /tmp/missing)"
}

backups() { find /backups -name "$1" | wc -l; }

expect() { [ "$1" = "$2" ] || die "$3: got $1, want $2"; }

set_up() {
  step "set up"
  mkdir -p /data /backups
  echo hello >/data/a.txt
  rclone config create here local >/dev/null
  echo "a long backup secret" >/tmp/secret
  "$program" server init web
  "$program" destination add main --remote here --bucket /backups
  "$program" job add files --path /data --schedule "0 2 * * *" --backup-password-file /tmp/secret
}

cron_text() { cat /etc/cron.d/snapback 2>/dev/null || crontab -l 2>/dev/null || true; }

all() {
  if ! command -v curl >/dev/null && ! command -v wget >/dev/null; then packages curl ca-certificates; fi
  command -v tar >/dev/null || packages tar
  program=$bin
  install_snapback 2.0.0-beta.1
  grep -q "Next, set it up: snapback" /tmp/out || die "the next step is not named"
  tools mariadb postgresql
  set_up
  cron_text | grep -q "$bin backup files --scheduled" || die "no cron entry: $(cron_text)"

  step "backup, update, rollback"
  snapback backup files
  snapback update --yes
  snapback version | grep -q 2.0.0-beta.2 || die "not updated"
  snapback backup files
  snapback rollback --yes
  snapback version | grep -q 2.0.0-beta.1 || die "not rolled back"
  snapback backup files
  expect "$(backups '*.age')" 3 backups
  snapback restore files --files /data --to /restored --yes
  expect "$(cat "$(find /restored -name a.txt)")" hello "restored file"

  step "uninstall"
  snapback uninstall --yes
  [ ! -e $bin ] || die "the program is still there"
  if cron_text | grep -q snapback; then die "still in cron: $(cron_text)"; fi
  [ -e /etc/snapback/config.toml ] || die "the settings are gone"
  expect "$(backups '*.age')" 3 backups

  install_snapback 2.0.0-beta.2
  grep -q "Your settings stay" /tmp/out || die "the settings were not found again"
  snapback list files
}

mysql() {
  if ! command -v curl >/dev/null && ! command -v wget >/dev/null; then packages curl ca-certificates; fi
  command -v tar >/dev/null || packages tar
  program=$bin
  install_snapback 2.0.0-beta.1
  tools mysql
}

v1() {
  packages curl ca-certificates rclone zip unzip jq cron default-mysql-client
  program=$bin
  step "Snapback 1"
  bash /test/testdata/v1-install.sh </dev/null
  mkdir -p /data /backups/old
  echo hello >/data/a.txt
  rclone config create here local >/dev/null
  cat >/etc/snapback/config.conf <<'EOF'
RCLONE_REMOTE="here"
S3_BUCKET="/backups"
S3_PATH_PREFIX="old"
DB_DRIVER="mysql"
BACKUP_PREFIX="backup"
BACKUP_DATABASE=false
BACKUP_FILES=true
ZIP_PASSWORD="testpass123"
VERIFY_UPLOAD=false
WEBHOOK_URL=""
FILES_INCLUDE=("/data")
FILES_EXCLUDE=()
KEEP_ALL_BACKUPS_FOR_DAYS=7
KEEP_DAILY_BACKUPS_FOR_DAYS=16
KEEP_WEEKLY_BACKUPS_FOR_WEEKS=8
KEEP_MONTHLY_BACKUPS_FOR_MONTHS=4
KEEP_YEARLY_BACKUPS_FOR_YEARS=2
DELETE_OLDEST_WHEN_EXCEEDS_MB=5000
EOF
  chmod 600 /etc/snapback/config.conf
  echo "0 2 * * * $bin backup >> /var/log/snapback.log 2>&1" | crontab -
  crontab -l >/tmp/cron
  snapback backup
  expect "$(backups '*.zip')" 1 "ZIPs"
  cp $bin /tmp/v1

  install_snapback 2.0.0-beta.1
  grep -q "Snapback 1 stays in charge" /tmp/out || die "nothing about version 1"
  cmp $bin /tmp/v1 || die "the script of version 1 changed"
  program=/usr/local/bin/snapback-v2
  "$program" import-v1
  crontab -l | cmp - /tmp/cron || die "the crontab changed too early"
  sleep 1
  sh -c "$(cut -d' ' -f6- /tmp/cron)"
  expect "$(backups '*.zip')" 2 "ZIPs after the import"

  step "switch"
  "$program" import-v1 --activate
  [ ! -e "$program" ] || die "snapback-v2 is still there"
  snapback version | grep -q 2.0.0-beta.1 || die "the command is still version 1"
  if crontab -l 2>/dev/null | grep -q '>>'; then die "the cron line of version 1 is still there"; fi
  cron_text | grep -q "$bin backup main --scheduled" || die "no cron entry: $(cron_text)"
  cmp /var/lib/snapback/v1/snapback /tmp/v1 || die "the script of version 1 was not kept"
  snapback backup main
  expect "$(backups '*.age')" 1 "new backups"
  zip=$(basename "$(find /backups -name '*.zip' | head -1)")
  snapback list main | grep -q "$zip" || die "the ZIP is not listed"
  snapback restore main --backup "$zip" --files / --to /restored --yes
  expect "$(cat "$(find /restored -name a.txt)")" hello "restored file"

  step "a separate one for a user"
  useradd -m ann
  if su - ann -c "$bin rollback --yes" >/tmp/out 2>&1; then die "a user went back to another version of root's"; fi
  grep -q "sudo snapback" /tmp/out || die "sudo is not named: $(cat /tmp/out)"
  su - ann -c "curl -fsSL $server/install.sh | sh -s -- --separate 2.0.0-beta.1 && bin/snapback server init ann"
  [ -e /home/ann/.snapback/config.toml ] || die "the user has no settings"
}

"$1"
echo "== done"
