#!/bin/bash
# build.sh — in-container Windows amd64 cross-compile for VorPilot.
#
# Run by the desktop workflow (.github/workflows/desktop.yml) and by a local
# release build, inside the Dockerfile.amd64 builder image, mounted with:
#   /app/src            ← this repository, the whole tree (read-only)
#   /out                ← the output directory (writable)
# Env vars:
#   VERSION             ← the release version (vX.Y.Z git tag), for main.version + scout Version ldflags
#   UPDATE_REPO         ← per-channel release repo (owner/name); empty → no updater
#   HOST_UID / HOST_GID ← for final chown of /out
#
# Output:
#   /out/vorpilot-windows-amd64.exe         ← raw exe, auto-update channel
#   /out/vorpilot-windows-amd64-setup.exe   ← NSIS installer, first-install
#   /out/.nsis-amd64/build/windows/…        ← RENDERED nsis sources, so the
#                                             signing machine can repack the
#                                             installer around a signed exe.
#                                             Dot-prefixed to stay out of the
#                                             publish globs.
#
# Why cross-compile from Linux rather than host-native: Homebrew's NSIS
# 3.12 on Apple Silicon / Sequoia crashes in the stub writer with
# std::bad_alloc (reinstall --build-from-source does not fix). Debian
# bookworm's NSIS is a separate, working build. Cross-compiling the .exe
# itself via mingw also keeps the toolchain isolated from host drift.

set -euo pipefail

: "${VERSION:?VERSION must be set by caller}"
: "${UPDATE_REPO:=}"
: "${HOST_UID:?HOST_UID must be set by caller}"
: "${HOST_GID:?HOST_GID must be set by caller}"
# BUILD_MODE selects desktop/build/ldflags.sh's mode — see linux/build.sh. The
# app has no build tier.
: "${BUILD_MODE:=release}"

# Frontend debug switch derived from BUILD_MODE — see linux/build.sh
# for the reasoning. Windows needs this more than anywhere else: it is the only
# platform whose release-tier stdio-mute has already hidden a startup crash.
case "${BUILD_MODE}" in
  debug) VITE_DEBUG_BUILD=true ;;
  *)     VITE_DEBUG_BUILD= ;;
esac

# No secrets reach this container — see linux/build.sh.

# The toolchain this image must contain — same check and reasons as in
# linux/build.sh: builder images carry no version, and a stale one would build
# the release with the old Go. No garble — see linux/build.sh.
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

# Container runs as root (simplest interaction with the root-owned Go
# cache pre-populated during image build — see linux/build.sh for the
# same rationale). Chown /out on exit so artifacts land as the host
# user rather than root.
trap 'chown -R "${HOST_UID}:${HOST_GID}" /out 2>/dev/null || true' EXIT

echo "=== VorPilot Windows amd64 build ==="
echo "VERSION=${VERSION}"
echo "UPDATE_REPO=${UPDATE_REPO:-<none: updates off>}"

echo "--- mount sanity ---"
ls -la /app/src/go.mod /app/src/desktop/wails.json 2>&1
echo "--- end mount sanity ---"

# --- Writable work dir (same structure as linux/build.sh) ---
SRC=/tmp/src
rm -rf "$SRC"
mkdir -p "$SRC"
cp -a /app/src/. "$SRC/"
# No .git in the copy — same reasons as in linux/build.sh (VCS stamping, root vs
# host-owned files); the version comes from VERSION.
rm -rf "$SRC/.git"

# Drop host-populated frontend/node_modules: rollup/esbuild ship
# platform-specific native binaries (@rollup/rollup-darwin-arm64 etc.)
# that fail MODULE_NOT_FOUND when invoked under linux. Wails'
# frontend:install reinstalls clean linux-x64 natives from npm.
# dist stays as an empty directory with a placeholder for the bindings
# compile (//go:embed all:dist) — see linux/build.sh.
rm -rf "$SRC/frontend/node_modules"
rm -rf "$SRC/frontend/dist" "$SRC/frontend/dist-web" "$SRC/desktop/build/bin"
mkdir -p "$SRC/frontend/dist" && touch "$SRC/frontend/dist/.placeholder"

# vite takes the app version from VORP_APP_VERSION (no .git in the copy).
export VORP_APP_VERSION="${VERSION}"

WORK="$SRC/desktop"
cd "$WORK"

# --- Stamp ldflags ---
# Single source of truth: desktop/build/ldflags.sh, the same `make desktop`
# (the darwin release build) uses.
LDFLAGS=$(BUILD_MODE="${BUILD_MODE}" VERSION="${VERSION}" \
  UPDATE_REPO="${UPDATE_REPO}" \
  "$WORK/build/ldflags.sh")

# --- Version of the exe's properties, the installer and the uninstall entry ---
# Wails takes it from wails.json, which holds a placeholder. Windows wants X.Y.Z
# there, so a test build's suffix (X.Y.Z-debug.1) is left out.
PRODUCT_VERSION="${VERSION%%-*}" node -e '
  const fs = require("fs")
  const project = JSON.parse(fs.readFileSync("wails.json", "utf8"))
  project.info.productVersion = process.env.PRODUCT_VERSION
  fs.writeFileSync("wails.json", JSON.stringify(project, null, 2))'

# --- Wails Windows cross-compile + NSIS packaging ---
# -nsis: wails generates wails_tools.nsh from wails.json, then invokes
#   makensis on build/windows/installer/project.nsi. Single command
#   produces both the raw exe and the installer exe.
# -webview2 download: first-launch on target will fetch the WebView2
#   runtime from Microsoft if absent (default Edge Chromium shim is
#   present on Win10 2004+ / Win11 — this covers older machines).
# CC / CXX: point Go to the mingw cross-compiler for any CGO-linked
#   deps; Wails' own Windows path no longer requires CGO but we set it
#   defensively so build doesn't silently fall back to native cc.
echo "Running wails build -platform windows/amd64 -nsis…"
CC=x86_64-w64-mingw32-gcc \
CXX=x86_64-w64-mingw32-g++ \
VITE_DEBUG_BUILD="${VITE_DEBUG_BUILD}" \
  wails build \
    -platform windows/amd64 \
    -nsis \
    -webview2 download \
    -trimpath \
    -ldflags "${LDFLAGS}"

# Wails outputs:
#   build/bin/vorpilot.exe                      (from wails.json "outputfilename")
#   build/bin/VorPilot-amd64-installer.exe      (from project.nsi OutFile, using INFO_PROJECTNAME)
RAW_EXE="${WORK}/build/bin/vorpilot.exe"
NSIS_EXE="${WORK}/build/bin/VorPilot-amd64-installer.exe"
test -x "$RAW_EXE"  || { echo "wails build did not produce $RAW_EXE" >&2; exit 1; }
test -f "$NSIS_EXE" || { echo "wails build did not produce $NSIS_EXE" >&2; exit 1; }

file "$RAW_EXE"
file "$NSIS_EXE"

# Canonical pipeline names (no VERSION infix here — release-package
# renames to vorpilot-v$VERSION-windows-amd64{,-setup}.exe at package
# time, matching the linux AppImage convention).
cp "$RAW_EXE"  /out/vorpilot-windows-amd64.exe
cp "$NSIS_EXE" /out/vorpilot-windows-amd64-setup.exe

# --- Export the RENDERED NSIS sources so the Mac can repack ---
# The installer that just came out of wails embeds an UNSIGNED exe. Signing
# happens elsewhere (no signing credentials ever come here), so the installer has
# to be rebuilt there around the signed binary — and that needs these files.
#
# It must be the rendered tree, not the one in git: wails_tools.nsh in the repo
# is still a Go template, and not only in the !ifndef-guarded INFO_* block —
# wails.associateFiles / wails.associateCustomProtocols carry
# {{range .Info.FileAssociations}} in their macro bodies, and project.nsi inserts
# both. makensis over the unrendered file fails.
#
# The directory SHAPE matters as much as the files: project.nsi writes
# OutFile "..\..\bin\…", resolved relative to the .nsi. Flatten this and the
# repack writes somewhere unexpected or fails.
#
# webview2/ holds the bootstrapper project.nsi packs (scripts/webview2-setup).
# The tmp/ copy that wails writes at every -nsis build is not used.
#
# The leading dot keeps the directory out of every publish glob (*.exe and
# friends) and out of plain `ls`.
NSIS_SRC=/out/.nsis-amd64/build/windows
echo "--- exporting rendered NSIS sources to $NSIS_SRC ---"
rm -rf /out/.nsis-amd64
mkdir -p "$NSIS_SRC/installer/webview2"
cp "${WORK}/build/windows/icon.ico"                                   "$NSIS_SRC/icon.ico"
cp "${WORK}/build/windows/installer/project.nsi"                      "$NSIS_SRC/installer/project.nsi"
cp "${WORK}/build/windows/installer/wails_tools.nsh"                  "$NSIS_SRC/installer/wails_tools.nsh"
cp "${WORK}/build/windows/installer/webview2/MicrosoftEdgeWebview2Setup.exe" "$NSIS_SRC/installer/webview2/"

# Fail loudly here rather than in the repack: an unrendered .nsh means wails
# changed how it generates the installer, and the resulting makensis error would
# be far from its cause.
if grep -q '{{' "$NSIS_SRC/installer/wails_tools.nsh"; then
  echo "wails_tools.nsh still contains Go template markers — wails did not render it" >&2
  grep -n '{{' "$NSIS_SRC/installer/wails_tools.nsh" | head -5 >&2
  exit 1
fi
echo "exported:"; find "$NSIS_SRC" -type f | sort

echo "=== Done ==="
ls -lh /out/vorpilot-windows-amd64*.exe
