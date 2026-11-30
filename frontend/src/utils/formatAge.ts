/**
 * formatAge - Format millisecond duration to compact kubectl-style age string
 *
 * Output: "0s", "42s", "9m", "3h", "14d"
 * Single-unit only (no "9m53s"), negative values clamped to "0s".
 */
export function formatAge(deltaMs: number): string {
  if (deltaMs < 0) return '0s'
  const seconds = Math.floor(deltaMs / 1000)
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}m`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}h`
  const days = Math.floor(hours / 24)
  return `${days}d`
}
