#!/usr/bin/env bash
# install-desktop-deps.sh — the system libraries the Desktop app links on Linux
# (GTK 3 and WebKitGTK 4.1, through cgo) and a C toolchain: needed to compile
# desktop/ at all, for its tests as for its build. Debian / Ubuntu.
# Nothing to do when every package is already installed: a self-hosted runner's
# job image may carry them, and then no job downloads them again.
set -euo pipefail
packages=(build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev)
# dpkg-query fails for a package it has never seen, and prints a status other
# than "installed" for one removed or half-installed.
if status="$(dpkg-query -W -f='${db:Status-Status}\n' "${packages[@]}" 2>/dev/null)" &&
  ! grep -qvx installed <<<"$status"; then
  echo "✓ GTK 3 and WebKitGTK 4.1 development files (already installed)"
  exit 0
fi
sudo=""
[ "$(id -u)" = 0 ] || sudo=sudo
$sudo apt-get update -qq
# env after sudo: sudo resets the environment, a variable before it is lost.
$sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
  "${packages[@]}" >/dev/null
echo "✓ GTK 3 and WebKitGTK 4.1 development files"
