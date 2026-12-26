#!/usr/bin/env bash
# ci-meta.sh — what this build is, from the event that started it: a vX.Y.Z tag
# is release X.Y.Z; a release's pull request (branch release/vX.Y.Z, passed in
# as HEAD_REF) checks that version before it is tagged; a manual run is a check
# of its branch. Whether a release is
# published depends on the repository, not on the tag: only where the variable
# PUBLISH is true (the release workflow passes vars.PUBLISH in). Elsewhere the
# same tag builds and checks everything and publishes nothing — a rehearsal.
# Writes the step's outputs to $GITHUB_OUTPUT:
#   version        stamped inside the images (Scout's and the web UI's version)
#   tag            the images' tag and the chart's appVersion
#   chart_version  the chart's version (its tag in the chart registry)
#   release        true for a release tag only
#   publish        true for a release this repository publishes, once, never overwritten
# Whether a release is the latest is decided where it is used (is-latest.sh).
set -euo pipefail

case "${GITHUB_REF:?}:${HEAD_REF:-}" in
  refs/tags/v*)
    version="${GITHUB_REF#refs/tags/v}"
    [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "error: tag v$version is not vX.Y.Z" >&2; exit 1; }
    tag="$version"
    chart_version="$version"
    release=true
    ;;
  *:release/*)
    # The version the tag will release, so that its images, chart and notes are
    # checked as they will be.
    version="${HEAD_REF#release/v}"
    [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "error: $HEAD_REF is not release/vX.Y.Z" >&2; exit 1; }
    tag="$version"
    chart_version="$version"
    release=false
    ;;
  *)
    # A check of a branch: nothing is built for publication.
    version="dev-${GITHUB_SHA:0:12}"
    tag=dev
    chart_version=0.0.0-dev
    release=false
    ;;
esac

publish=false
if [ "$release" = true ] && [ "${PUBLISH:-}" = true ]; then
  publish=true
fi

{
  echo "version=$version"
  echo "tag=$tag"
  echo "chart_version=$chart_version"
  echo "release=$release"
  echo "publish=$publish"
} >>"${GITHUB_OUTPUT:?}"
echo "build: version $version, images and appVersion $tag, chart $chart_version, release $release, publish $publish"
