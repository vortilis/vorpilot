#!/usr/bin/env bash
# package-chart.sh — deploy/chart packaged for a release, with
# deploy/docs/server-ce.md as its README.md: its version and
# appVersion, and its default images in the registry the release pushes to (the
# chart's own defaults name the public release images). The commit it is built
# from goes into its annotations (a rerun recognises its own publication by
# it). Checks that the package renders exactly these images.
#   package-chart.sh <image-registry> <chart-version> <app-version> <out-dir>
set -euo pipefail

registry="${1:?usage: package-chart.sh <image-registry> <chart-version> <app-version> <out-dir>}"
version="${2:?}"
app_version="${3:?}"
out="${4:?}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

cp -R deploy/chart "$work/vpce"
# The chart's README (helm show readme, chart catalogs) is the install guide.
cp deploy/docs/server-ce.md "$work/vpce/README.md"
! grep -q '^annotations:' "$work/vpce/Chart.yaml" || { echo "error: Chart.yaml has annotations of its own; merge them here" >&2; exit 1; }
printf 'annotations:\n  org.opencontainers.image.revision: "%s"\n' "${GITHUB_SHA:?}" >>"$work/vpce/Chart.yaml"
values="$work/vpce/values.yaml"
awk -v registry="$registry" '
  /^[a-zA-Z]/ { section = $1 }
  (section == "scout:" || section == "frontend:") && /^    repository: / {
    sub(/repository: .*\/vorpilot-/, "repository: " registry "/vorpilot-")
  }
  { print }
' "$values" >"$values.new"
mv "$values.new" "$values"

mkdir -p "$out"
helm package "$work/vpce" --version "$version" --app-version "$app_version" -d "$out" >/dev/null
package="$out/vpce-$version.tgz"
[ -s "$package" ] || { echo "error: helm package wrote no $package" >&2; exit 1; }

rendered="$(helm template vpce "$package" -n vp-ce -f deploy/chart/ci/minimal-values.yaml)"
for image in vorpilot-scout-ce vorpilot-frontend-ce; do
  grep -qF "image: $registry/$image:$app_version" <<<"$rendered" ||
    { echo "error: $package does not render $registry/$image:$app_version" >&2; exit 1; }
done
echo "✓ $package: chart $version, images $registry/vorpilot-*-ce:$app_version"
