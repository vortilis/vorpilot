#!/usr/bin/env bash
# build-cache.sh keep|trim — the caches Go and golangci-lint keep between runs.
# Each clears its own of whatever nobody used for five days, as the first
# command that builds something ends. More time than that passes between two
# releases, so the command that installs a tool threw away what the tests and
# the lint after it needed, and they compiled everything again.
#   keep   before the job's first go command: puts the clearing off. trim.txt
#          holds the time of the last one, and there is one a day at most.
#   trim   at the job's end: clears Go's cache of what was not used for days,
#          now that all the job used is new. golangci-lint's stays: it is small,
#          and what it knows of the dependencies is read only after a change.
set -euo pipefail

go_cache="$(go env GOCACHE)"
lint_cache="${GOLANGCI_LINT_CACHE:-$HOME/.cache/golangci-lint}"
case "${1:-}" in
  keep)
    for cache in "$go_cache" "$lint_cache"; do
      mkdir -p "$cache"
      date +%s >"$cache/trim.txt"
    done
    ;;
  trim)
    # The entries alone, which lie in directories: not trim.txt beside them.
    [ ! -d "$go_cache" ] || find "$go_cache" -mindepth 2 -type f -mtime +5 -delete
    ;;
  *) echo "usage: build-cache.sh keep | trim" >&2; exit 2 ;;
esac
