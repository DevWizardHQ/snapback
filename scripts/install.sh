#!/bin/sh
# Installs Snapback 2: https://github.com/DevWizardHQ/snapback
# Usage: install.sh [--separate] [version]

set -eu

site=https://github.com/DevWizardHQ/snapback
root_folder=/usr/local/bin
root_settings=/etc/snapback

say() { printf '%s\n' "$*"; }

stop() {
  printf 'Snapback was not installed: %s\n' "$*" >&2
  exit 1
}

has() { command -v "$1" >/dev/null 2>&1; }

fetch() {
  if has curl; then
    curl -fsSL --proto '=https' --connect-timeout 20 --speed-limit 1 --speed-time 60 "$1" -o "$2" || return 1
  else
    wget -q -T 60 "$1" -O "$2" || return 1
  fi
  [ -s "$2" ]
}

terminal() { [ -t 1 ] && (: </dev/tty) 2>/dev/null; }

agree() {
  terminal || return 1
  printf '%s [y/N] ' "$1" >/dev/tty
  read -r answer </dev/tty || return 1
  case $answer in y | Y | yes) return 0 ;; esac
  return 1
}

home_of() {
  if has getent; then
    getent passwd "$1" | cut -d: -f6
  elif has dscl; then
    dscl . -read "/Users/$1" NFSHomeDirectory | sed 's/^NFSHomeDirectory: //'
  fi
}

installed_in() { [ -e "$1/config.toml" ] || [ -e "$1/config.conf" ]; }

# Settings of root and of an ordinary user do not know of each other.
check_user() {
  if [ "$(id -u)" != 0 ]; then
    if [ -d "$root_settings" ]; then
      stop "this server has a Snapback of root already. Run the same command with sudo, or add --separate for one of your own."
    fi
    return
  fi
  caller=${SUDO_USER:-root}
  if [ "$caller" = root ] || [ -d "$root_settings" ]; then return; fi
  home=$(home_of "$caller")
  if [ -z "$home" ] || ! installed_in "$home/.snapback"; then return; fi
  say "The user $caller has a Snapback already, with settings in $home/.snapback."
  say "Installed with sudo, Snapback starts with settings of its own, and does not see those."
  agree "Install a separate one for root?" ||
    stop "to update the one of $caller, run the same command without sudo. To install a separate one for root, add --separate."
}

main() {
  version='' separate=''
  for arg; do
    case $arg in
      --separate) separate=1 ;;
      -*) stop "unknown option $arg" ;;
      *) version=${arg#v} ;;
    esac
  done

  has curl || has wget || stop "it needs curl or wget."
  has tar || stop "it needs tar."
  if has sha256sum; then sum='sha256sum'; elif has shasum; then sum='shasum -a 256'; else stop "it needs sha256sum or shasum."; fi

  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) stop "there is no version for $(uname -s)." ;;
  esac
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) stop "there is no version for $(uname -m) processors." ;;
  esac

  [ -n "$separate" ] || check_user

  if [ "$(id -u)" = 0 ]; then folder=$root_folder; else folder=$HOME/bin; fi
  mkdir -p "$folder" || stop "$folder cannot be made."
  temp=$(mktemp -d "$folder/.snapback-install.XXXXXX") || stop "this user may not write to $folder."
  trap 'rm -rf "$temp"' EXIT
  trap 'exit 130' HUP INT TERM

  if [ -z "$version" ]; then
    fetch "$site/releases/latest/download/checksums.txt" "$temp/checksums.txt" ||
      stop "no stable release of Snapback 2 was found. Check the internet connection. For a beta, add its version from $site/releases to the command: sh -s -- 2.0.0-beta.1"
    version=$(sed -n "s/^[0-9a-f]*  snapback_\(.*\)_${os}_$arch\.tar\.gz\$/\1/p" "$temp/checksums.txt")
  fi
  case $version in
    1.*) stop "version $version is older than Snapback 2." ;;
    '' | *[!0-9A-Za-z.-]*) stop "there is no release for this system with the version \"$version\"." ;;
  esac

  file=snapback_${version}_${os}_$arch.tar.gz
  say "Downloading Snapback $version for $os/$arch"
  fetch "$site/releases/download/v$version/checksums.txt" "$temp/checksums.txt" || stop "version $version cannot be downloaded from $site/releases."
  fetch "$site/releases/download/v$version/$file" "$temp/$file" || stop "$file cannot be downloaded from $site/releases."
  want=$(sed -n "s/^\([0-9a-f]*\)  $file\$/\1/p" "$temp/checksums.txt")
  got=$($sum "$temp/$file" | cut -d' ' -f1)
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    stop "the download is damaged, or is not the released file."
  fi
  tar -xzf "$temp/$file" -C "$temp" snapback || stop "$file cannot be unpacked."

  placed=$("$temp/snapback" self-install "$folder") || stop "see the message above."
  rm -rf "$temp"
  trap - EXIT

  say "Snapback $version is installed: $placed"
  start=$placed
  case :$PATH: in
    *:"$folder":*) start=${placed##*/} ;;
    *) [ "$(id -u)" = 0 ] || say "To start it by its name, add this line to ~/.profile: export PATH=\"\$HOME/bin:\$PATH\"" ;;
  esac
  [ "$(id -u)" != 0 ] || [ -z "${SUDO_USER:-}" ] || start="sudo $placed"
  case $placed in
    *-v2) say "Snapback 1 stays in charge of the backups until you switch, and keeps the name snapback until then." ;;
  esac

  if [ "$(id -u)" = 0 ]; then settings=$root_settings; else settings=$HOME/.snapback; fi
  if [ -e "$settings/config.toml" ]; then
    say "Your settings stay as they are."
  elif terminal; then
    exec "$placed" </dev/tty
  else
    "$placed" missing-tools || true
    say "Next, set it up: $start"
  fi
}

main "$@"
