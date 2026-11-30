#!/usr/bin/env bash
# install-desktop-deps.sh — the system libraries the Desktop app links on Linux
# (GTK 3 and WebKitGTK 4.1, through cgo) and a C toolchain: needed to compile
# desktop/ at all, for its tests as for its build. Debian / Ubuntu.
set -euo pipefail
sudo=""
[ "$(id -u)" = 0 ] || sudo=sudo
$sudo apt-get update -qq
# env after sudo: sudo resets the environment, a variable before it is lost.
$sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
  build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev >/dev/null
echo "✓ GTK 3 and WebKitGTK 4.1 development files"
