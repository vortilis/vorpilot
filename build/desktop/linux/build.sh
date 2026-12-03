#!/bin/bash
# build.sh — in-container Linux AppImage build for VorPilot.
#
# Run by the desktop workflow (.github/workflows/desktop.yml) and by a local
# release build, inside the Dockerfile.{amd64,arm64} builder images mounted with:
#   /app/src            ← this repository, the whole tree (read-only):
#                         Scout and the Desktop shell are one Go module
#   /out                ← the output directory (writable)
# Env vars:
#   VERSION             ← the release version (from the vX.Y.Z git tag)
#   UPDATE_REPO         ← per-channel release repo (owner/name); empty → no updater
#   TARGET_ARCH         ← amd64 | arm64
#
# Output: /out/vorpilot-linux-${TARGET_ARCH}.AppImage
#
# Why not a multi-stage Dockerfile: the source is large, copying it
# into layers would inflate every image rebuild.
# Bind-mount keeps rebuilds fast and decouples source changes from
# toolchain changes.

set -euo pipefail

: "${VERSION:?VERSION must be set by caller}"
: "${UPDATE_REPO:=}"
: "${TARGET_ARCH:?TARGET_ARCH must be set by caller (amd64 | arm64)}"
: "${HOST_UID:?HOST_UID must be set by caller (for chown at end)}"
: "${HOST_GID:?HOST_GID must be set by caller}"
# BUILD_MODE selects desktop/build/ldflags.sh's mode; the default keeps a direct
# shell invocation a plain release. The app has no build tier.
: "${BUILD_MODE:=release}"

# The frontend's debug switch follows the Go one rather than being passed
# separately: BUILD_MODE=debug already means "this build exists to be watched",
# and a build whose Go side writes a log while terser has stripped every
# console.* from the frontend is debuggable in exactly half the places you need.
# Derived here instead of threaded through docker -e so the two cannot drift.
case "${BUILD_MODE}" in
  debug) VITE_DEBUG_BUILD=true ;;
  *)     VITE_DEBUG_BUILD= ;;
esac

# No secrets reach this container: the Desktop has no licensing and its
# updater reads the public release repository anonymously.

# The toolchain this image must contain — scripts/go-toolchain's pins, passed by
# the caller. Builder images carry no version in their name, so one built before
# a bump would quietly build the release with the old Go.
# Asked from / with GOTOOLCHAIN=local: inside the module an older Go
# would fetch the toolchain line's Go and report that one instead of its own.
# No garble: the Desktop is open source and ships unobfuscated.
: "${EXPECT_GO:?EXPECT_GO must be set by caller (scripts/go-toolchain versions)}"
: "${EXPECT_WAILS:?EXPECT_WAILS must be set by caller}"
# awk reads to the end: `| head -1` would close the pipe early, and the
# SIGPIPE of wails fails the pipeline under pipefail.
have_go=$(cd / && GOTOOLCHAIN=local go env GOVERSION)
have_wails=$(wails version | awk 'NR == 1')
if [ "$have_go" != "$EXPECT_GO" ] || [ "$have_wails" != "$EXPECT_WAILS" ]; then
  echo "ERROR: the builder image has Go $have_go, Wails $have_wails;" >&2
  echo "       the build pins Go $EXPECT_GO, Wails $EXPECT_WAILS." >&2
  echo "       Rebuild the builder image from build/desktop/." >&2
  exit 1
fi
export GOTOOLCHAIN=local

# The container runs as root — simplest way to interact with the
# root-owned Go cache pre-populated during image build. At the end we
# chown /out/* to the host user's UID/GID so they aren't stranded as
# root-owned on the host filesystem. (Running --user $(id -u) instead
# trips over the pre-populated root-owned /tmp/go-build from the
# `go install wails` layer.)
trap 'chown -R "${HOST_UID}:${HOST_GID}" /out 2>/dev/null || true' EXIT

case "$TARGET_ARCH" in
  amd64|arm64) ;;
  *) echo "Unsupported TARGET_ARCH: $TARGET_ARCH" >&2; exit 1 ;;
esac

echo "=== VorPilot Linux ${TARGET_ARCH} build ==="
echo "VERSION=${VERSION}"
echo "UPDATE_REPO=${UPDATE_REPO:-<none: updates off>}"

# Sanity check mounts — these have burned time before when a Makefile
# tweak silently dropped a volume.
echo "--- mount sanity ---"
ls -la /app/src/go.mod /app/src/desktop/wails.json 2>&1
echo "--- end mount sanity ---"

# --- Writable work dir ---
# /app/src is mounted read-only. Wails writes to desktop/build/bin/ and
# regenerates frontend/wailsjs/, so we need a writable copy of the tree.
SRC=/tmp/src
rm -rf "$SRC"
mkdir -p "$SRC"
cp -a /app/src/. "$SRC/"
# The mount is the repository root, so the copy brings .git along. Drop it: Go
# would stamp VCS info from it and, the files being owned by the host user while
# this container runs as root, fail with "dubious ownership"; the version comes
# from VERSION, not from git.
rm -rf "$SRC/.git"

# Drop any host-populated frontend/node_modules. npm installs
# platform-specific native binaries (@rollup/rollup-<os>-<arch>,
# @esbuild/<os>-<arch>, etc.) — the host's darwin-arm64 ones trip
# rollup/vite in a linux container with MODULE_NOT_FOUND at `require
# (native.js)` time. Wails' `frontend:install` (npm install) fires
# before every build; forcing a clean tree here lets it grab the
# correct linux-<arch> binaries from the registry.
rm -rf "$SRC/frontend/node_modules"

# Similarly wipe any pre-built frontend/dist and wails-generated
# bindings from the host — both get regenerated by wails build, and
# stale versions from the host can leak into the AppImage. dist itself
# stays as an empty directory with a placeholder: wails compiles the
# frontend package (//go:embed all:dist) for the bindings before it
# builds the frontend, and the embed pattern must match a file.
rm -rf "$SRC/frontend/dist" "$SRC/frontend/dist-web" "$SRC/desktop/build/bin"
mkdir -p "$SRC/frontend/dist" && touch "$SRC/frontend/dist/.placeholder"

# vite takes the app version from VORP_APP_VERSION (the copy has no .git
# to read a tag from); the caller's VERSION is the release tag's version.
export VORP_APP_VERSION="${VERSION}"

WORK="$SRC/desktop"
cd "$WORK"

# --- Stamp ldflags ---
# Single source of truth: desktop/build/ldflags.sh, the same `make desktop`
# (the darwin release build) uses.
LDFLAGS=$(BUILD_MODE="${BUILD_MODE}" VERSION="${VERSION}" \
  UPDATE_REPO="${UPDATE_REPO}" \
  "$WORK/build/ldflags.sh")

# --- Wails build for target arch ---
# Linux wails build produces a single executable (no .app bundle
# wrapper). Output path: build/bin/<outputfilename> ← "vorpilot".
# No -obfuscated: the Desktop is open source and ships unobfuscated.
echo "Running wails build -platform linux/${TARGET_ARCH}…"
# -tags webkit2_41: Wails defaults to the webkit2gtk-4.0 pkg-config
# path (Ubuntu 22.04's version); Debian bookworm ships 4.1. The
# webkit2_41 build tag points cgo at the 4.1 pkg-config name. If we
# ever move the builder image to a 4.0-only distro, flip the tag.
VITE_DEBUG_BUILD="${VITE_DEBUG_BUILD}" \
  wails build \
    -platform "linux/${TARGET_ARCH}" \
    -tags webkit2_41 \
    -trimpath \
    -ldflags "${LDFLAGS}"

BINARY="${WORK}/build/bin/vorpilot"
test -x "$BINARY" || { echo "Wails build did not produce $BINARY" >&2; exit 1; }
file "$BINARY"

# --- AppDir staging ---
APPDIR=/tmp/AppDir
rm -rf "$APPDIR"
mkdir -p "$APPDIR"

# Inline desktop file — nothing elaborate, just enough for menu
# integration on GNOME/KDE/XFCE launchers. No file associations yet
# (kube-config deeplinking is not covered).
cat > /tmp/vorpilot.desktop <<'EOF'
[Desktop Entry]
Name=VorPilot
GenericName=Kubernetes Desktop Client
Comment=Lightweight, feature-rich Kubernetes UI for CLI veterans
Exec=vorpilot %U
Icon=vorpilot
Terminal=false
Type=Application
Categories=Development;System;
StartupWMClass=VorPilot
EOF

# Icon — reuse the same appicon.png the macOS bundle embeds. linuxdeploy
# looks for <icon-file> and copies it to AppDir/<icon>.png for the
# menu-entry icon as well as AppDir/.DirIcon for the AppImage's
# thumbnail. linuxdeploy accepts only standard icon sizes (≤512), but
# our repo's appicon.png is 1024x1024 to match macOS's Retina
# expectation. Resize here rather than shipping a second pre-sized PNG.
convert "${WORK}/build/appicon.png" -resize 512x512 /tmp/vorpilot.png

# --- Package with linuxdeploy (thin AppImage, system webkit/gtk) ---
# --executable triggers dep collection via ldd.
# --exclude-library strips webkit2gtk/gtk/javascriptcoregtk from the
# bundle so the AppImage relies on the user's system libraries. This
# matches Wails' idiomatic Linux distribution (app compiled against,
# and dynamically loading, the host's webview stack). System deps:
#   libwebkit2gtk-4.1-0, libgtk-3-0, libjavascriptcoregtk-4.1-0
# Modern distros (Debian 12+, Ubuntu 24.04+, Fedora 39+) have these
# by default. Ubuntu 22.04 has only webkit2gtk-4.0 — we'll ship a
# parallel AppImage built against 4.0 when tester demand shows up.
# --output appimage invokes appimagetool on the prepared AppDir.
# VERSION env var lets linuxdeploy stamp the AppImage filename; we
# override it with a final mv to our canonical naming.
cd /tmp
export VERSION
linuxdeploy \
  --appdir "$APPDIR" \
  --executable "$BINARY" \
  --desktop-file /tmp/vorpilot.desktop \
  --icon-file /tmp/vorpilot.png \
  --exclude-library 'libwebkit2gtk-*.so*' \
  --exclude-library 'libjavascriptcoregtk-*.so*' \
  --exclude-library 'libgtk-*.so*' \
  --exclude-library 'libgdk-*.so*' \
  --exclude-library 'libgdk_pixbuf-*.so*' \
  --exclude-library 'libsoup-*.so*' \
  --exclude-library 'libglib-*.so*' \
  --exclude-library 'libgobject-*.so*' \
  --exclude-library 'libgio-*.so*' \
  --exclude-library 'libgmodule-*.so*' \
  --exclude-library 'libpango-*.so*' \
  --exclude-library 'libpangoft2-*.so*' \
  --exclude-library 'libpangocairo-*.so*' \
  --exclude-library 'libcairo-*.so*' \
  --exclude-library 'libcairo-gobject.so*' \
  --exclude-library 'libatk-*.so*' \
  --exclude-library 'libharfbuzz-*.so*' \
  --exclude-library 'libharfbuzz-icu.so*' \
  --exclude-library 'libicu*.so*' \
  --exclude-library 'libX*.so*' \
  --exclude-library 'libxcb*.so*' \
  --exclude-library 'libxkb*.so*' \
  --exclude-library 'libwayland-*.so*' \
  --exclude-library 'libepoxy*.so*' \
  --exclude-library 'libfreetype*.so*' \
  --exclude-library 'libfontconfig*.so*' \
  --exclude-library 'libssl.so*' \
  --exclude-library 'libcrypto.so*' \
  --exclude-library 'libcurl*.so*' \
  --exclude-library 'libdbus-*.so*' \
  --exclude-library 'libudev*.so*' \
  --exclude-library 'libavcodec*.so*' \
  --exclude-library 'libavformat*.so*' \
  --exclude-library 'libavutil*.so*' \
  --exclude-library 'libavfilter*.so*' \
  --exclude-library 'libswresample*.so*' \
  --exclude-library 'libswscale*.so*' \
  --exclude-library 'libSvtAv1*.so*' \
  --exclude-library 'libaom*.so*' \
  --exclude-library 'libvpx*.so*' \
  --exclude-library 'libdav1d*.so*' \
  --exclude-library 'libx264*.so*' \
  --exclude-library 'libx265*.so*' \
  --exclude-library 'libflite*.so*' \
  --exclude-library 'libopus*.so*' \
  --exclude-library 'libvorbis*.so*' \
  --exclude-library 'libogg*.so*' \
  --exclude-library 'libtheora*.so*' \
  --exclude-library 'libspeex*.so*' \
  --exclude-library 'libFLAC*.so*' \
  --exclude-library 'libmp3lame*.so*' \
  --exclude-library 'libvulkan*.so*' \
  --exclude-library 'libEGL*.so*' \
  --exclude-library 'libGL*.so*' \
  --exclude-library 'libGLX*.so*' \
  --exclude-library 'libnspr*.so*' \
  --exclude-library 'libnss*.so*' \
  --exclude-library 'libsqlite*.so*' \
  --exclude-library 'libxml*.so*' \
  --exclude-library 'libxslt*.so*' \
  --exclude-library 'libzstd*.so*' \
  --exclude-library 'liblz4*.so*' \
  --exclude-library 'libgnutls*.so*' \
  --exclude-library 'libsystemd*.so*' \
  --output appimage

# linuxdeploy names the output as <Name>-<VERSION>-<arch>.AppImage
# e.g. VorPilot-0.1.6-x86_64.AppImage. Normalize to our pipeline
# convention: vorpilot-linux-${TARGET_ARCH}.AppImage (no VERSION in
# filename — versioning is encoded in the release tag and the embedded
# main.version ldflag).
mv /tmp/VorPilot-*.AppImage "/out/vorpilot-linux-${TARGET_ARCH}.AppImage"
chmod +x "/out/vorpilot-linux-${TARGET_ARCH}.AppImage"

echo "=== Done: /out/vorpilot-linux-${TARGET_ARCH}.AppImage ==="
ls -lh "/out/vorpilot-linux-${TARGET_ARCH}.AppImage"
file "/out/vorpilot-linux-${TARGET_ARCH}.AppImage"
