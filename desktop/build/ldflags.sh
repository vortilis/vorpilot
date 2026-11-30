#!/bin/bash
# ldflags.sh — the one source of the Desktop app's linker flags, for every build of
# it: the Makefile (`make desktop`, `desktop-debug`, `desktop-dev`) and any other
# build, a container build of another platform included. One place, so a new flag
# cannot reach one build and miss another.
#
# Usage:
#   VERSION=1.2.3 [UPDATE_REPO=owner/name] [BUILD_MODE=release|debug|dev] \
#     [TARGET_OS=darwin TARGET_ARCH=arm64|amd64] ./ldflags.sh
#   TARGET_ARCH=arm64|amd64 ./ldflags.sh uuid   — the macOS executable's fixed
#     Mach-O UUID for that architecture, as `dwarfdump --uuid` prints it (the
#     Makefile checks the built app against it)
# UPDATE_REPO is the release repository the updater polls; absent or empty means
# no updater (the default for any build of the open source).
#
# The app carries no secrets: nothing is stamped but the version, the mode and the
# update repository, which the updater reads anonymously.
#
# Modes:
#   dev       — version stamp only (default)
#   release   — version + -s -w + main.releaseBuild=true (`make desktop`)
#   debug     — version + main.debugBuild=true (`make desktop-debug`, file logging)
#
# Fixed Mach-O UUID (TARGET_OS=darwin only). macOS keys the app's Local Network
# permission on the main executable's LC_UUID and finds the app by its bundle id.
# Go derives the UUID from the build's content, so every rebuild gets a new one;
# with two copies of the app on disk (a fresh build next to the installed app, a
# release bundle, a mounted DMG) the system resolves the bundle id to one copy,
# caches its UUID, finds the running app's UUID differs and revokes the
# permission again — connections to private addresses fail with "no route to
# host" while the toggle in System Settings stays on. One UUID per architecture
# for every build and every version makes all copies the same program to it, and
# an update keeps the permission. Apple expects each slice of a universal binary
# to carry its own UUID, hence two values, and no universal build: `-B` would give
# both slices the same one. `-B` takes exactly 32 hex digits here (a shorter value
# is zero-padded). Linux and Windows get no `-B`: there it only adds an ELF build
# id, which nothing reads.

set -eu

: "${TARGET_OS:=}"
: "${TARGET_ARCH:=}"

# The fixed UUIDs. Never change them: a new value is a new program to macOS, and
# every user is asked for the Local Network permission again.
macho_uuid() {
  case "${TARGET_ARCH}" in
    arm64) echo "2A0B257B-0EA1-42B5-BDAC-2A52056F1771" ;;
    amd64) echo "BA7F15BD-51F5-45C0-983E-84C3AE0CC652" ;;
    universal)
      echo "ldflags.sh: no universal macOS build — both slices would get one Mach-O UUID; build arm64 and amd64 apart" >&2
      return 1
      ;;
    *)
      echo "ldflags.sh: unknown macOS TARGET_ARCH '${TARGET_ARCH}' (expected: arm64 | amd64)" >&2
      return 1
      ;;
  esac
}

if [ "${1:-}" = uuid ]; then
  macho_uuid
  exit 0
fi

: "${VERSION:?VERSION required (the caller derives it from the vX.Y.Z git tag)}"
: "${UPDATE_REPO:=}"
: "${BUILD_MODE:=dev}"

SCOUT_VERSION_PKG="vortilis.com/vorpilot/internal/version"

LDFLAGS="-X main.version=${VERSION}"
LDFLAGS="${LDFLAGS} -X ${SCOUT_VERSION_PKG}.Version=${VERSION}"

# The update repository, stamped only when given; without it main.updateRepo
# stays empty and the app has no updater.
if [ -n "${UPDATE_REPO}" ]; then
  LDFLAGS="${LDFLAGS} -X main.updateRepo=${UPDATE_REPO}"
fi

if [ "${TARGET_OS}" = darwin ]; then
  uuid="$(macho_uuid)"
  LDFLAGS="${LDFLAGS} -B 0x$(echo "${uuid}" | tr -d - | tr 'A-F' 'a-f')"
fi

case "${BUILD_MODE}" in
  release)
    LDFLAGS="-s -w ${LDFLAGS} -X main.releaseBuild=true"
    ;;
  debug)
    LDFLAGS="${LDFLAGS} -X main.debugBuild=true"
    ;;
  dev)
    ;;
  *)
    echo "ldflags.sh: unknown BUILD_MODE '${BUILD_MODE}' (expected: dev | release | debug)" >&2
    exit 1
    ;;
esac

echo "${LDFLAGS}"
