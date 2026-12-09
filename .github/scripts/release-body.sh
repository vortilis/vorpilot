#!/usr/bin/env bash
# release-body.sh — the text of release X.Y.Z's release object, on stdout: the
# CHANGELOG's ## [X.Y.Z] section (scripts/release-notes ce, from the tag's
# checkout), then a "## Desktop" section with the Desktop app's files when it is
# released too, then "## Server CE" with its images and chart. One text for
# both makers of the release: the release job (publish-release.sh) when it
# creates the release, and the Desktop release when it makes the draft the
# release job then publishes — a release's notes are never rewritten, so both
# must write the same.
#
# The notes come first and are ### subsections only. (The Desktop app does not
# read this text: its What's new has its own notes, features/whatsnew.)
#   release-body.sh <X.Y.Z> [--desktop]
# Environment: REGISTRY, CHART_REGISTRY; CHART_INDEX_URL, when the chart is also
# listed in an HTTPS chart repository; with --desktop, GITHUB_SERVER_URL and
# GITHUB_REPOSITORY (the release's own repository, where its files are).
set -euo pipefail

version="${1:?usage: release-body.sh <X.Y.Z> [--desktop]}"
desktop=false
case "${2:-}" in
  "") ;;
  --desktop) desktop=true ;;
  *) echo "error: unknown option $2" >&2; exit 1 ;;
esac
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "error: $version is not X.Y.Z" >&2; exit 1; }

scripts/release-notes ce "$version"

if [ "$desktop" = true ]; then
  # The installers' names carry no version, so the same names under
  # releases/latest/download always give the newest release's.
  files="${GITHUB_SERVER_URL:?}/${GITHUB_REPOSITORY:?}/releases/download/v$version"
  cat <<EOF

## Desktop

- macOS, Apple silicon: [vorpilot-darwin-arm64.dmg]($files/vorpilot-darwin-arm64.dmg)
- macOS, Intel: [vorpilot-darwin-amd64.dmg]($files/vorpilot-darwin-amd64.dmg)
- Windows: [vorpilot-windows-amd64-setup.exe]($files/vorpilot-windows-amd64-setup.exe)
- Linux x86-64: [vorpilot-linux-amd64.AppImage]($files/vorpilot-linux-amd64.AppImage)

checksums.txt lists every file's SHA-256 and is signed (Ed25519); the app verifies both before it updates itself.
EOF
fi

if [ -n "${CHART_INDEX_URL:-}" ]; then
  chart="    helm repo add vorpilot $CHART_INDEX_URL
    helm install vpce vorpilot/vpce --version $version --namespace vp-ce --create-namespace -f values.yaml

or from the OCI registry:

    helm install vpce oci://${CHART_REGISTRY:?}/vpce --version $version --namespace vp-ce --create-namespace -f values.yaml"
else
  chart="    helm install vpce oci://${CHART_REGISTRY:?}/vpce --version $version --namespace vp-ce --create-namespace -f values.yaml"
fi
cat <<EOF

## Server CE

Images:
- ${REGISTRY:?}/vorpilot-scout-ce:$version
- $REGISTRY/vorpilot-frontend-ce:$version

Chart:

$chart
EOF
