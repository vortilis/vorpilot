#!/usr/bin/env bash
# check-image.sh — an image is what this build says it is, before it is pushed:
# the version stamped inside is the build's, and Scout is the core's own binary
# (its main package, nothing of an extension laid in at internal/enterprise).
#   check-image.sh scout|frontend <image> <version>
set -euo pipefail

component="${1:?usage: check-image.sh scout|frontend <image> <version>}"
image="${2:?}"
version="${3:?}"
work="$(mktemp -d)"
container="$(docker create "$image")"
trap 'docker rm -f "$container" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT

fail() { echo "error: $image: $*" >&2; exit 1; }

case "$component" in
  scout)
    docker cp "$container:/usr/local/bin/scout" "$work/scout"
    grep -aqF "$version" "$work/scout" || fail "does not carry version $version"
    # The build info's main package line, anchored at its end (not
    # cmd/scout-something); binary bytes precede it on the same line.
    grep -aqE $'path\tvortilis\\.com/vorpilot/cmd/scout$' "$work/scout" || fail "is not built from ./cmd/scout"
    ! grep -aqF "vortilis.com/vorpilot/internal/enterprise" "$work/scout" || fail "carries internal/enterprise"
    ;;
  frontend)
    docker cp "$container:/usr/share/nginx/html" "$work/html"
    [ -s "$work/html/index.html" ] || fail "has no index.html"
    grep -rqF "$version" "$work/html/assets" || fail "the web UI does not carry version $version"
    ;;
  *)
    fail "unknown component $component"
    ;;
esac
echo "✓ $image: $component, version $version"
