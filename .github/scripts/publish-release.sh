#!/usr/bin/env bash
# publish-release.sh — the release object of a vX.Y.Z tag: the CHANGELOG's
# ## [X.Y.Z] section as its notes (scripts/release-notes, run from the tag's
# checkout), where its images and chart are, and its files attached (the chart
# package and the cluster scripts). GitHub's REST API and a GitHub-compatible
# forge's (/api/v1) take the same release body and differ only in how a file is
# attached.
#
# Resumable, so a rerun of a failed job finishes the work instead of being
# refused: a new release is created as a draft, gets its files, and only then
# is published; a release that exists gets the files it lacks and is published
# if still a draft. Its notes are never rewritten.
#   publish-release.sh <tag> <file>...
# Environment: GITHUB_SERVER_URL, GITHUB_API_URL, GITHUB_REPOSITORY,
# GITHUB_TOKEN, REGISTRY, CHART_REGISTRY; CHART_INDEX_URL, when the chart is
# also listed in an HTTPS chart repository; MAKE_LATEST (true or false), whether
# a new release takes the forge's Latest mark (only the highest version does).
set -euo pipefail

tag="${1:?usage: publish-release.sh <tag> <file>...}"
shift
[ "$#" -gt 0 ] || { echo "error: no files to attach" >&2; exit 1; }
version="${tag#v}"
api="${GITHUB_API_URL:?}"
repository="${GITHUB_REPOSITORY:?}"
auth="Authorization: token ${GITHUB_TOKEN:?}"
for file in "$@"; do
  [ -s "$file" ] || { echo "error: no file $file" >&2; exit 1; }
done

# A top-level field of the release JSON in $1 (booleans as true/false).
field() {
  python3 -c '
import json, sys
value = json.load(sys.stdin).get(sys.argv[1])
print("" if value is None else str(value).lower() if isinstance(value, bool) else value)
' "$2" <<<"$1"
}

# The names of the files attached to the release JSON in $1, one per line.
asset_names() {
  python3 -c 'import json, sys; [print(a.get("name", "")) for a in json.load(sys.stdin).get("assets") or []]' <<<"$1"
}

# The release of $tag among the newest releases, drafts included: GitHub's
# /releases/tags/{tag} answers only for published ones, and a draft left by a
# failed run must be resumed, not doubled. Prints its JSON, or nothing.
find_release() {
  curl -fsS "$api/repos/$repository/releases?per_page=100" -H "$auth" -H "Accept: application/json" |
    TAG="$tag" python3 -c '
import json, os, sys
for release in json.load(sys.stdin):
    if release.get("tag_name") == os.environ["TAG"]:
        print(json.dumps(release))
        break
'
}

release="$(find_release)"
if [ -n "$release" ]; then
  echo "release $tag exists — resuming"
else
  # The tag's CHANGELOG section (the meta job refused the tag without one).
  notes="$(scripts/release-notes ce "$version")"
  if [ -n "${CHART_INDEX_URL:-}" ]; then
    chart="    helm repo add vorpilot $CHART_INDEX_URL
    helm install vpce vorpilot/vpce --version $version --namespace vp-ce --create-namespace -f values.yaml

or from the OCI registry:

    helm install vpce oci://${CHART_REGISTRY:?}/vpce --version $version --namespace vp-ce --create-namespace -f values.yaml"
  else
    chart="    helm install vpce oci://${CHART_REGISTRY:?}/vpce --version $version --namespace vp-ce --create-namespace -f values.yaml"
  fi
  body="$notes

Images:
- ${REGISTRY:?}/vorpilot-scout-ce:$version
- $REGISTRY/vorpilot-frontend-ce:$version

Chart:

$chart"
  payload="$(TAG="$tag" BODY="$body" LATEST="${MAKE_LATEST:-false}" python3 -c '
import json, os
print(json.dumps({"tag_name": os.environ["TAG"], "name": os.environ["TAG"], "body": os.environ["BODY"],
                  "draft": True, "prerelease": False,
                  "make_latest": "true" if os.environ["LATEST"] == "true" else "false"}))')"
  release="$(curl -fsS -X POST "$api/repos/$repository/releases" -H "$auth" \
    -H "Content-Type: application/json" -H "Accept: application/json" -d "$payload")"
fi
id="$(field "$release" id)"
[ -n "$id" ] || { echo "error: the release of $tag has no id" >&2; exit 1; }

attached="$(asset_names "$release")"
for file in "$@"; do
  name="$(basename "$file")"
  if grep -qxF "$name" <<<"$attached"; then
    echo "$name is attached already"
    continue
  fi
  case "$name" in
    *.tgz) type=application/gzip ;;
    *) type=application/octet-stream ;;
  esac
  if [ "${GITHUB_SERVER_URL:?}" = "https://github.com" ]; then
    upload="$(field "$release" upload_url)"
    curl -fsS -X POST "${upload%%\{*}?name=$name" -H "$auth" -H "Content-Type: $type" \
      --data-binary "@$file" >/dev/null
  else
    curl -fsS -X POST "$api/repos/$repository/releases/$id/assets?name=$name" -H "$auth" \
      -F "attachment=@$file" >/dev/null
  fi
  echo "attached $name"
done

if [ "$(field "$release" draft)" = true ]; then
  # The Latest mark is given when the draft is published, so it is said again here.
  publish="$(LATEST="${MAKE_LATEST:-false}" python3 -c '
import json, os
print(json.dumps({"draft": False, "make_latest": "true" if os.environ["LATEST"] == "true" else "false"}))')"
  curl -fsS -X PATCH "$api/repos/$repository/releases/$id" -H "$auth" \
    -H "Content-Type: application/json" -H "Accept: application/json" -d "$publish" >/dev/null
fi
echo "✓ release $tag with $(for file in "$@"; do basename "$file"; done | paste -sd ' ' -)"
