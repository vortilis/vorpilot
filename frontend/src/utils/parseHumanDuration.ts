/**
 * parseHumanDuration - Parse Go duration.HumanDuration() string to total seconds
 *
 * Handles all formats: Xs, XmYs, Xm, XhYm, Xh, XdYh, Xd, XyYd, Xy
 * Returns null for unparseable values (<none>, -, empty, <invalid>).
 */
export function parseHumanDuration(str: string): number | null {
  if (!str || str === '<none>' || str === '-' || str === '<invalid>') return null
  const m = str.match(/^(?:(\d+)y)?(?:(\d+)d)?(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$/)
  if (!m) return null
  const [, y, d, h, min, s] = m
  if (!y && !d && !h && !min && !s) return null
  return (+(y ?? 0)) * 365 * 86400
       + (+(d ?? 0)) * 86400
       + (+(h ?? 0)) * 3600
       + (+(min ?? 0)) * 60
       + (+(s ?? 0))
}
