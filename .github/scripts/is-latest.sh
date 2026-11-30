#!/usr/bin/env bash
# is-latest.sh — whether release X.Y.Z is the highest vX.Y.Z tag of the
# repository, read when it is needed (the checkout must hold the tags): the
# latest image tag and the release page's Latest mark move only to it, so they
# never go back — not when releases overlap, nor when an older release's failed
# job is rerun after a newer one came out. Prints true or false.
#   is-latest.sh <version>
set -euo pipefail

version="${1:?usage: is-latest.sh <version>}"
highest="$(git tag --list 'v[0-9]*.[0-9]*.[0-9]*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)"
if [ "$highest" = "v$version" ]; then echo true; else echo false; fi
