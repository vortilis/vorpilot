/**
 * format-utils.ts — Shared formatting utilities.
 *
 * Extracted to avoid duplication across stores, components, and adapters.
 */

/**
 * Format bytes into human-readable string.
 * @param bytes — Number of bytes
 * @param zeroLabel — What to show for 0/invalid values (default '0 B')
 */
export function formatBytes(bytes: number, zeroLabel = '0 B'): string {
  if (bytes <= 0 || !Number.isFinite(bytes)) return zeroLabel
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.max(0, Math.floor(Math.log(bytes) / Math.log(1024))), units.length - 1)
  return `${(bytes / Math.pow(1024, i)).toFixed(1)} ${units[i]}`
}

/**
 * formatBytesIEC — Format bytes using IEC binary units (KiB, MiB, GiB, TiB).
 * Preferred for storage/disk display (matches df, kubectl top output).
 *
 * Difference from formatBytes():
 *   formatBytes()    → SI-like names (KB, MB, GB) — used for generic display
 *   formatBytesIEC() → IEC standard names (KiB, MiB, GiB) — used for storage metrics
 * Both use 1024-based division.
 */
export function formatBytesIEC(bytes: number, decimals = 1): string {
  if (bytes <= 0 || !Number.isFinite(bytes)) return '0 B'
  const k = 1024
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), units.length - 1)
  const value = bytes / Math.pow(k, i)
  return `${value.toFixed(decimals)} ${units[i]}`
}

/**
 * Format ISO timestamp to HH:mm:ss.SSS (24-hour with milliseconds).
 * Used by log display components and copy-to-clipboard formatting.
 * Falls back to raw string on invalid input.
 */
export function formatLogTimestamp(ts: string): string {
  try {
    const date = new Date(ts)
    const time = date.toLocaleTimeString('en-US', { hour12: false })
    const ms = date.getMilliseconds().toString().padStart(3, '0')
    return `${time}.${ms}`
  } catch {
    return ts
  }
}
