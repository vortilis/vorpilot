/**
 * objectSize.ts — the two size limits a created object meets, and how its size
 * is shown. Pure.
 *
 * The hub refuses a manifest whose text is over 1 MiB (its limit on one apply
 * request), and the API server refuses a ConfigMap or Secret whose values
 * together are over 1 MiB (keys are not counted; a binary value counts its
 * bytes, not its base64 text). The manifest's limit is the stricter one for
 * binary data: base64 adds a third, and YAML indents every line of a text.
 */

/** The largest manifest the hub takes in one request, in bytes. */
export const MAX_MANIFEST_BYTES = 1024 * 1024
/** The largest total of a ConfigMap's or Secret's values the API server takes, in bytes. */
export const MAX_DATA_BYTES = 1024 * 1024

const encoder = new TextEncoder()

/** Bytes of a text in UTF-8. */
export function utf8Bytes(text: string): number {
  return encoder.encode(text).length
}

/** Bytes a base64 text decodes to (no whitespace inside). */
export function base64Bytes(text: string): number {
  const padding = text.endsWith('==') ? 2 : text.endsWith('=') ? 1 : 0
  return Math.max(0, Math.floor((text.length * 3) / 4) - padding)
}

/**
 * A size for people: "812 B", "12.4 KiB", "1.04 MiB". MiB keeps two decimals:
 * near the 1 MiB limits one would round 1.04 MiB down to "1.0 MiB of 1.0 MiB".
 */
export function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`
}

/** The refusal of a manifest over the hub's limit, or null. */
export function manifestSizeError(manifest: string): string | null {
  const bytes = utf8Bytes(manifest)
  if (bytes <= MAX_MANIFEST_BYTES) return null
  return `The object is too large to send: ${formatSize(bytes)} of ${formatSize(MAX_MANIFEST_BYTES)}.`
}
