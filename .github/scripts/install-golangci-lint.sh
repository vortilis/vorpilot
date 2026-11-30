#!/usr/bin/env bash
# install-golangci-lint.sh — the pinned golangci-lint, checked against its
# pinned sha256 before it runs (an unchecked download would be one more thing a
# compromised mirror could swap). Bump the version and both checksums together
# (golangci-lint-<version>-checksums.txt of the release).
set -euo pipefail

version=2.15.0
case "$(uname -m)" in
  x86_64) arch=amd64; sha256=9b7fe6a6bf6334b98decf8d86b11415ea7889afdabdd1959fdce23af2a9ebcea ;;
  aarch64 | arm64) arch=arm64; sha256=b4d8f17068b35ee6060cc2f69a16fb48740d706fbba81661c318649c114a6998 ;;
  *) echo "error: no pinned golangci-lint for $(uname -m)" >&2; exit 1 ;;
esac

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
name="golangci-lint-$version-linux-$arch"
archive="$work/$name.tar.gz"
curl -fsSL "https://github.com/golangci/golangci-lint/releases/download/v$version/$name.tar.gz" -o "$archive"
echo "$sha256  $archive" | sha256sum -c --quiet -
tar -xzf "$archive" -C "$work"
sudo=""
[ "$(id -u)" = 0 ] || sudo=sudo
$sudo install -m 0755 "$work/$name/golangci-lint" /usr/local/bin/golangci-lint
golangci-lint version
