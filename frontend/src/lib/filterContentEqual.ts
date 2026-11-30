/**
 * filterContentEqual.ts — content-equality comparator for filter arrays.
 *
 * Shared by fieldFilterStore and labelFilterStore: the content-idempotency
 * guard that lets every mutator early-return before reassigning filters.value
 * (and before syncToUrl), so a no-op mutation does not churn array identity and
 * regenerate FilterChip :key=filter.id.
 *
 * Generalizes the per-slice guard in fieldFilterStore to the
 * whole filters array. UNORDERED by design: setKeyValues rebuilds as
 * [...kept, ...added] and setFromSelector follows the parser's serialized
 * order, so a content-equal array can differ in element order — positional
 * comparison would yield false "changed" verdicts.
 *
 * Value is compared strict === (undefined-safe): {type:'exists'} (value
 * undefined) is NOT equal to {type:'equals', value:''}. Encoding is
 * collision-free for the inputs this comparator sees: `type` is a closed enum
 * (equals|notEquals|exists|notExists) that never contains a control byte, and
 * K8s label/field selector keys and values are control-char-free, so the \x00
 * field separators and the \x01 (undefined) / \x02 (string) value sentinels
 * cannot be forged from real key/type/value content. undefined value is encoded
 * distinctly from the empty string (\x01 vs \x02 + '').
 */

/** Minimal structural shape both FieldFilter and LabelFilter satisfy. */
export interface FilterContent {
  key: string
  value?: string
  type: string
}

/**
 * True iff `a` and `b` hold the same multiset of (key, value, type) triples,
 * regardless of element order. value is matched by strict equality, with
 * undefined kept distinct from every string (including '').
 *
 * Pure: no side effects, no reactive/router dependency.
 */
export function filterContentEqual(
  a: ReadonlyArray<FilterContent>,
  b: ReadonlyArray<FilterContent>,
): boolean {
  if (a === b) return true
  if (a.length !== b.length) return false

  // Encode each filter to a composite key, collision-free for real K8s
  // selector content (type is a closed enum; keys/values carry no control
  // bytes). The \x00 separator delimits fields; value === undefined gets a
  // sentinel ('\x01') that no string value (including '') can produce,
  // preserving the exists vs equals-empty distinction.
  const encode = (f: FilterContent): string => {
    const v = f.value === undefined ? '\x01' : `\x02${f.value}`
    return `${f.key}\x00${f.type}\x00${v}`
  }

  // Multiset compare: count occurrences in `a`, decrement for `b`, fail fast.
  const counts = new Map<string, number>()
  for (const f of a) {
    const k = encode(f)
    counts.set(k, (counts.get(k) ?? 0) + 1)
  }
  for (const f of b) {
    const k = encode(f)
    const c = counts.get(k)
    if (c === undefined) return false
    if (c === 1) counts.delete(k)
    else counts.set(k, c - 1)
  }
  return counts.size === 0
}
