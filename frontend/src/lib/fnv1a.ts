/**
 * fnv1a.ts — FNV-1a 32-bit hash as 8 lowercase hex chars.
 *
 * A short, deterministic, synchronous hash for building Kubernetes resource
 * names (the node suffix of a debug pod, the user part of a shell pod name):
 * the same input always gives the same name, so a later apply or delete finds
 * the same objects. Not for security — crypto.subtle would make callers async
 * for no gain here.
 *
 * Hashes UTF-16 code units (charCodeAt), as the node suffix always has; changing
 * that would rename the node-targeted debug pods already running.
 */

/** FNV-1a (32-bit) of `input`, zero-padded to 8 hex chars. */
export function fnv1aHex(input: string): string {
  let h = 0x811c9dc5 // FNV-1a offset basis (32-bit)
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i)
    h = Math.imul(h, 0x01000193) // FNV prime
  }
  return (h >>> 0).toString(16).padStart(8, '0')
}
