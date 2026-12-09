/**
 * weight.ts — a preferred term's weight as typed: 1–100 in Kubernetes. An
 * empty or unreadable field changes nothing, so clearing it to type 80 does
 * not leave 1 behind and turn the result into 18.
 */
export function parseWeight(text: string | number): number | undefined {
  const n = typeof text === 'number' ? text : Number.parseInt(text, 10)
  return Number.isNaN(n) ? undefined : Math.min(100, Math.max(1, n))
}
