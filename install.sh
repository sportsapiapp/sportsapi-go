#!/bin/sh
# Installs the sportsapi CLI (https://sportsapi.app) from the latest GitHub release:
#   curl -fsSL https://raw.githubusercontent.com/sportsapiapp/sportsapi-go/main/install.sh | sh
# Options (environment): SPORTSAPI_VERSION=1.2.3 (default: latest), SPORTSAPI_INSTALL_DIR
# (default: /usr/local/bin when writable, else ~/.local/bin), SPORTSAPI_DOWNLOAD_URL (a mirror of
# the releases/download directory).
# Needs a GitHub release made by .goreleaser.yaml (archives sportsapi_<version>_<os>_<arch>.tar.gz
# and checksums.txt); until the first one, install with go install (README.md).
set -eu

REPO="sportsapiapp/sportsapi-go"
VERSION="${SPORTSAPI_VERSION:-}"

fail() { echo "install.sh: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required"; }

need uname
need tar
if command -v curl >/dev/null 2>&1; then
  fetch() { curl -fsSL "$1" -o "$2"; }
  fetch_stdout() { curl -fsSL "$1"; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { wget -qO "$2" "$1"; }
  fetch_stdout() { wget -qO- "$1"; }
else
  fail "curl or wget is required"
fi

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "unsupported OS $(uname -s); on Windows download the .zip from https://github.com/$REPO/releases" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "unsupported architecture $(uname -m)" ;;
esac

if [ -z "$VERSION" ]; then
  VERSION=$(fetch_stdout "https://api.github.com/repos/$REPO/releases/latest" |
    sed -n 's/.*"tag_name": *"v\{0,1\}\([^"]*\)".*/\1/p' | head -n 1)
  [ -n "$VERSION" ] || fail "could not find the latest release of $REPO"
fi
VERSION="${VERSION#v}"

archive="sportsapi_${VERSION}_${os}_${arch}.tar.gz"
base="${SPORTSAPI_DOWNLOAD_URL:-https://github.com/$REPO/releases/download}/v${VERSION}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

echo "Downloading sportsapi $VERSION ($os/$arch)…"
fetch "$base/$archive" "$tmp/$archive"
fetch "$base/checksums.txt" "$tmp/checksums.txt"

want=$(grep " $archive\$" "$tmp/checksums.txt" | cut -d ' ' -f 1)
[ -n "$want" ] || fail "$archive is not in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
  got=$(sha256sum "$tmp/$archive" | cut -d ' ' -f 1)
else
  got=$(shasum -a 256 "$tmp/$archive" | cut -d ' ' -f 1)
fi
[ "$want" = "$got" ] || fail "checksum mismatch for $archive"

tar -xzf "$tmp/$archive" -C "$tmp" sportsapi

dir="${SPORTSAPI_INSTALL_DIR:-}"
if [ -z "$dir" ]; then
  if [ -w /usr/local/bin ]; then dir=/usr/local/bin; else dir="$HOME/.local/bin"; fi
fi
mkdir -p "$dir"
install -m 0755 "$tmp/sportsapi" "$dir/sportsapi"
echo "Installed $dir/sportsapi"
case ":$PATH:" in
  *":$dir:"*) ;;
  *) echo "Add $dir to your PATH to run sportsapi." ;;
esac
echo "Next: sportsapi login (get a key at https://sportsapi.app)"
