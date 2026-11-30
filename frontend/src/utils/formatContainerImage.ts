/**
 * formatContainerImage.ts — Display-formatting for container image strings.
 *
 * Used by QuickInfoBar (badge tooltip), which has only the container status,
 * to produce a single canonical image-display string (ContainerCard shows the
 * spec's image). Pure function, no dependencies, no side effects.
 *
 * Why this exists:
 *   kubelet may report `containerStatus.image` as a bare `sha256:<hex>` digest
 *   when the image was pulled by digest (pinned digest / pull-by-digest). The
 *   raw hash is unreadable; `containerStatus.imageID` carries the full
 *   `<registry>/<repo>@sha256:<digest>` form which we prefer for display.
 *
 * Contract:
 *   - Never throws on any input combination.
 *   - Returns '' iff both `image` and `imageID` are absent/empty.
 *   - When `image` is a tagged ref ("nginx:1.25", "repo:v2", ...) → returned verbatim.
 *   - When `image` is a digest-only "sha256:..." OR absent → output is derived
 *     from `imageID` (preferred, gives `<repo>@sha256:<12hex>`) or, as last
 *     resort, from `image` itself (truncated `sha256:<12hex>`).
 *   - Length cap: digest portion truncated to 12 hex chars (matches UX
 *     precedent in QuickInfoBar badge tooltips).
 */

const SHA_PREFIX = 'sha256:'
const DIGEST_HEX_LEN = 12 // 12 hex chars = 48 bits, ~enough to disambiguate
const DOCKER_PREFIX_RE = /^docker(?:-pullable)?:\/\//

/**
 * Format a K8s containerStatus image for human display.
 *
 * Rules (in order):
 *  1. If `image` is a non-empty tagged ref (does NOT start with "sha256:")
 *     → return verbatim (most common case: tagged images like "nginx:1.25").
 *     Early return — zero work.
 *  2. Otherwise (digest-only OR empty image) — if `imageID` is present and
 *     contains "@sha256:" → extract `<repo>@sha256:<12hex>` (strip docker
 *     prefix, truncate digest). If imageID has no "@sha256:" marker but is
 *     non-empty post-strip, return it as-is (pathological imageID format).
 *  3. Fallback: if image starts with "sha256:" → truncate to `sha256:<12hex>`
 *     (still better than the full 64-char hash). If image was empty and no
 *     usable imageID → return '' (caller decides how to render).
 *
 * @param image   containerStatus.image (may be a tag, full ref, "sha256:..." digest-only, or absent)
 * @param imageID containerStatus.imageID — optional `<registry>/<repo>@sha256:<digest>` or
 *                `docker(-pullable)://<registry>/<repo>@sha256:<digest>`
 * @returns Display string. Empty string only if image is empty/absent and imageID yields nothing.
 */
export function formatContainerImage(
  image: string | undefined,
  imageID: string | undefined,
): string {
  const img = image ?? ''

  // Case 1: non-empty tagged ref → return verbatim.
  // Guard `img.length > 0`: empty image must fall through to imageID path
  // (callers like QuickInfoBar pass image=undefined and rely on imageID).
  if (img.length > 0 && !img.startsWith(SHA_PREFIX)) {
    return img
  }

  // Case 2: digest-only (or empty) image + imageID present → derive repo + truncated digest.
  if (imageID) {
    const stripped = imageID.replace(DOCKER_PREFIX_RE, '')
    const shaIdx = stripped.indexOf('@' + SHA_PREFIX)
    if (shaIdx !== -1) {
      // "@sha256:" is 8 chars; keep 12 hex after that.
      return stripped.substring(0, shaIdx + 8 + DIGEST_HEX_LEN)
    }
    // imageID doesn't contain @sha256: — pathological, but use it if non-empty.
    if (stripped.length > 0) {
      return stripped
    }
  }

  // Case 3: digest-only image with no usable imageID → truncate the hash itself.
  // If image is empty too → returns '' (substring(0, 19) on '' === '').
  // "sha256:" (7 chars) + 12 hex = 19 chars total.
  return img.substring(0, SHA_PREFIX.length + DIGEST_HEX_LEN)
}
