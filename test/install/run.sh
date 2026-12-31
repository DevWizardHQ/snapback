#!/usr/bin/env bash
# Runs lifecycle.sh in containers, against a local copy of two releases. Needs Docker, Go and Python on Linux.
# Usage: run.sh [image]...
set -euo pipefail
cd "$(dirname "$0")/../.."

images=("$@")
[ ${#images[@]} -gt 0 ] || images=(ubuntu:22.04 ubuntu:24.04 debian:12 debian:13 almalinux:9 fedora:latest alpine:latest)

work=$(mktemp -d)
server=http://127.0.0.1:8099
cleanup() {
  [ -z "${pid:-}" ] || kill "$pid" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

arch=$(go env GOARCH)
own=github.com/DevWizardHQ/snapback/internal
mkdir -p "$work/www/api" "$work/logs"
list=''
for version in 2.0.0-beta.1 2.0.0-beta.2; do
  name=snapback_${version}_linux_$arch.tar.gz
  folder=$work/www/site/releases/download/v$version
  mkdir -p "$folder"
  CGO_ENABLED=0 go build -trimpath -o "$work/snapback" \
    -ldflags "-s -w -X $own/engine.Version=$version -X $own/update.api=$server/api -X $own/update.site=$server/site" ./cmd/snapback
  tar -czf "$folder/$name" -C "$work" snapback
  (cd "$folder" && sha256sum "$name" >checksums.txt)
  list="$list,{\"tag_name\":\"v$version\",\"body\":\"* a change\",\"published_at\":\"2027-01-12T10:00:00Z\",\"assets\":[{\"name\":\"$name\"}]}"
done
echo "[${list#,}]" >"$work/www/api/releases"
sed -e "s#^site=.*#site=$server/site#" -e "s# --proto '=https'##" scripts/install.sh >"$work/www/install.sh"
python3 -m http.server 8099 --bind 127.0.0.1 --directory "$work/www" >"$work/logs/server" 2>&1 &
pid=$!

one() { # image, part of the test
  log=$work/logs/${1//[:\/]/-}-$2
  if timeout 420 docker run --rm --network host -v "$PWD/test/install:/test:ro" "$1" sh /test/lifecycle.sh "$2" >"$log" 2>&1; then
    echo "✓ $1 $2 (${SECONDS}s)"
  else
    echo "✗ $1 $2 (${SECONDS}s)"
    touch "$work/failed"
    tail -60 "$log" | sed 's/^/    /'
  fi
}

pids=()
start() {
  while [ "$(jobs -rp | wc -l)" -gt 4 ]; do sleep 0.5; done # the server is one of them
  one "$@" &
  pids+=($!)
}
for image in "${images[@]}"; do
  start "$image" all
  start "$image" mysql
  if [ "$image" = ubuntu:24.04 ]; then start "$image" v1; fi
done
wait "${pids[@]}"
[ ! -e "$work/failed" ]
