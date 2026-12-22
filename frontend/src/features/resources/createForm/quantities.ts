/**
 * quantities.ts — exact arithmetic on Kubernetes quantities ("500m", "1Gi",
 * "1.5e3") for the checks of quotas and LimitRanges: a quantity becomes a
 * whole number of nano-units (BigInt), so "700m" and "0.7" are equal and
 * "1k" is a whole number. Floats would not do: parseMemValue gives
 * 0.7000000000000001 for "700m", and a check would refuse what the API takes.
 * Pure.
 *
 * Below a nano-unit a value is rounded up, as the API rounds a quantity it
 * stores.
 */

// valueTypes' quantity grammar, with groups for the parts.
const QUANTITY = /^([+-]?)(\d*)(?:\.(\d*))?(Ki|Mi|Gi|Ti|Pi|Ei|n|u|m|k|M|G|T|P|E|[eE][+-]?\d+)?$/

const BINARY: Record<string, number> = { Ki: 1, Mi: 2, Gi: 3, Ti: 4, Pi: 5, Ei: 6 }
const DECIMAL: Record<string, number> = { n: -9, u: -6, m: -3, k: 3, M: 6, G: 9, T: 12, P: 15, E: 18 }

/** Exponents beyond this are no quantity the API stores (it caps at about 2^63). */
const MAX_EXPONENT = 64

const pow10 = (n: number): bigint => 10n ** BigInt(n)

/** A quantity in nano-units, or null when the text is no quantity. */
export function toNano(text: string): bigint | null {
  const match = QUANTITY.exec(text.trim())
  if (!match) return null
  const [, sign, whole = '', fraction = '', suffix = ''] = match
  if (!whole && !fraction) return null
  let num = BigInt(`${whole}${fraction}` || '0') * pow10(9)
  let den = pow10(fraction.length)
  if (suffix in BINARY) num *= 1024n ** BigInt(BINARY[suffix])
  else {
    const exponent = suffix in DECIMAL ? DECIMAL[suffix] : suffix ? Number(suffix.slice(1)) : 0
    if (Math.abs(exponent) > MAX_EXPONENT) return null
    if (exponent >= 0) num *= pow10(exponent)
    else den *= pow10(-exponent)
  }
  // Rounded up to a nano-unit, away from zero.
  const nano = (num + den - 1n) / den
  return sign === '-' ? -nano : nano
}

/** -1, 0 or 1 as a is below, equal to or above b; null when either is no quantity. */
export function compareQuantities(a: string, b: string): number | null {
  const x = toNano(a)
  const y = toNano(b)
  if (x === null || y === null) return null
  return x < y ? -1 : x > y ? 1 : 0
}

/** Whether a quantity is a whole number ("3", "1k", "2e3"; not "1.5", "500m"). */
export function isWholeQuantity(text: string): boolean {
  const nano = toNano(text)
  return nano !== null && nano % pow10(9) === 0n
}

export function isNegativeQuantity(text: string): boolean {
  const nano = toNano(text)
  return nano !== null && nano < 0n
}

/** Whether ratio × min is above max: a LimitRange's maxLimitRequestRatio beyond max/min. */
export function ratioAbove(ratio: string, min: string, max: string): boolean {
  const r = toNano(ratio)
  const lo = toNano(min)
  const hi = toNano(max)
  if (r === null || lo === null || hi === null || lo <= 0n) return false
  return r * lo > hi * pow10(9)
}

/** Whether limit / request is above ratio (a container's limit against its request). */
export function overRatio(limit: string, request: string, ratio: string): boolean {
  const l = toNano(limit)
  const q = toNano(request)
  const r = toNano(ratio)
  if (l === null || q === null || r === null || q <= 0n) return false
  return l * pow10(9) > r * q
}
