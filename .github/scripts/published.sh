#!/usr/bin/env bash
# published.sh — whether a version is in its registry, telling "absent" apart
# from "could not tell": a registry error must never read as absent, or a
# release would overwrite a published version. Prints `present` or `absent`;
# fails on anything else.
#   published.sh image <image-ref>
#   published.sh chart <oci-chart-ref> <version>
set -euo pipefail

kind="${1:?usage: published.sh image <ref> | chart <ref> <version>}"
case "$kind" in
  image) out="$(docker buildx imagetools inspect "${2:?}" 2>&1)" && status=0 || status=$? ;;
  chart) out="$(helm show chart "${2:?}" --version "${3:?}" 2>&1)" && status=0 || status=$? ;;
  *) echo "error: unknown kind $kind" >&2; exit 2 ;;
esac

if [ "$status" = 0 ]; then
  echo present
elif grep -qiE 'not found|manifest unknown|name unknown|404' <<<"$out"; then
  echo absent
else
  echo "error: cannot tell whether $kind ${2} ${3:-} is published: $out" >&2
  exit 1
fi
