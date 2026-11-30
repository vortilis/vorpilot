#!/usr/bin/env bash
# remove-clusters.sh — removes clusters from a VorPilot Server CE installation
# (the chart in deploy/chart): takes the contexts out of its clusters Secret and
# restarts Scout. The same as add-clusters.sh --remove.
#
#   remove-clusters.sh [options] CONTEXT...
#
# Options:
#   --context NAME       the kubectl context of the cluster Server CE runs in (default: the current one)
#   -n, --namespace NS   the installation's namespace (default: vp-ce)
#   --secret NAME        the Secret (default: vpce-clusters)
#   -h, --help
#
# add-clusters.sh --list shows the installation's clusters. A ServiceAccount
# that add-clusters.sh --service-account created on a removed cluster stays
# there until you delete it (deploy/docs/server-ce.md, step 6).
set -euo pipefail

usage() {
  sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed -E 's/^# ?//'
}

[ $# -gt 0 ] || { usage >&2; exit 1; }
for arg in "$@"; do
  case "$arg" in
    --) break ;;
    -h | --help) usage; exit 0 ;;
    --list | --remove | --service-account | --role | --sa-namespace | --sa-name | --accept-long-lived-token)
      echo "error: $arg is not an option of remove-clusters.sh (see --help)" >&2
      exit 1
      ;;
  esac
done
exec "$(dirname "$0")/add-clusters.sh" --remove "$@"
