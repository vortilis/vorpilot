#!/usr/bin/env bash
# pr-verdict.sh — whether a release tag's commit passed the tests already: the
# release's pull request (branch release/vX.Y.Z of this repository) ran this
# workflow on that very commit before main was fast-forwarded to it, so its green
# run is the verdict, and the tag's run need not test the same tree again.
# Writes tested=true|false to $GITHUB_OUTPUT. Never fails the run: without a
# readable answer the tests simply run again (false), which costs only time.
# Needs GH_TOKEN with actions: read, and the release workflow's GITHUB_* values.
set -uo pipefail

workflow="${GITHUB_WORKFLOW_REF:?}"
workflow="${workflow%%@*}"
workflow="${workflow##*/}"
branch="release/v${GITHUB_REF_NAME#v}"

run="$(gh api "repos/$GITHUB_REPOSITORY/actions/workflows/$workflow/runs?event=pull_request&status=success&head_sha=$GITHUB_SHA&per_page=20" \
  --jq "[.workflow_runs[] | select(.head_branch == \"$branch\" and .head_repository.full_name == \"$GITHUB_REPOSITORY\")][0].html_url // empty")" || run=""

if [ -n "$run" ]; then
  echo "tested=true" >>"${GITHUB_OUTPUT:?}"
  echo "${GITHUB_SHA:0:12} passed the checks of its release pull request ($run): the tests are not run again"
else
  echo "tested=false" >>"${GITHUB_OUTPUT:?}"
  echo "no green run of $branch for ${GITHUB_SHA:0:12}: the tests run here"
fi
