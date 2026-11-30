#!/usr/bin/env bash
# install-helm.sh — the pinned Helm, checked against its pinned sha256 before it
# runs (an unchecked download would be one more thing a compromised mirror could
# swap). Bump the version and both checksums together.
set -euo pipefail

version=v3.19.0
case "$(uname -m)" in
  x86_64) arch=amd64; sha256=a7f81ce08007091b86d8bd696eb4d86b8d0f2e1b9f6c714be62f82f96a594496 ;;
  aarch64 | arm64) arch=arm64; sha256=440cf7add0aee27ebc93fada965523c1dc2e0ab340d4348da2215737fc0d76ad ;;
  *) echo "error: no pinned Helm for $(uname -m)" >&2; exit 1 ;;
esac

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
archive="$work/helm.tar.gz"
curl -fsSL "https://get.helm.sh/helm-$version-linux-$arch.tar.gz" -o "$archive"
echo "$sha256  $archive" | sha256sum -c --quiet -
tar -xzf "$archive" -C "$work"
sudo=""
[ "$(id -u)" = 0 ] || sudo=sudo
$sudo install -m 0755 "$work/linux-$arch/helm" /usr/local/bin/helm
helm version --short
