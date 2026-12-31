#!/bin/sh
# Restores a Redis that is a systemd service. It changes the real service, so run it only on a throwaway machine.
# usage: redis-systemd.sh SNAPBACK
set -eu
bin=$1
dir=$(mktemp -d)
echo redis-backup-password > "$dir/password"
s() { sudo env RCLONE_CONFIG_DISK_TYPE=alias RCLONE_CONFIG_DISK_REMOTE="$dir" "$bin" "$@"; }
is() {
  got=$(redis-cli get greeting)
  [ "$got" = "$1" ] || { echo "appendonly $mode: got '$got', want '$1'"; sudo journalctl -u redis-server -n 30; exit 1; }
}
s server init web
s destination add main --remote disk --bucket bucket
s job add cache --type redis --no-password --backup-password-file "$dir/password"
for mode in no yes; do
  redis-cli config set appendonly "$mode"
  redis-cli config rewrite
  sleep 2
  redis-cli set greeting "first $mode"
  s backup cache
  redis-cli set greeting second
  s restore cache --db redis --overwrite --yes
  is "first $mode"
  redis-cli set greeting third
  sleep 2
  redis-cli save
  sudo systemctl restart redis-server
  sleep 2
  is third
done
echo ok
