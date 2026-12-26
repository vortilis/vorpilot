/**
 * whatsNew.ts — which releases What's new tells about and how it folds them
 * into one digest. Pure: the caller passes the releases, the running version
 * and the last version the user was told about.
 *
 * After an update the digest covers every release after the last one shown up
 * to the running one, whatever way the update came (in the app, a package
 * manager, a download). The first start of the app shows nothing and only
 * remembers its version; a build without a version ('dev') is never told.
 *
 * Limits keep a jump over many releases short: at most MAX_ITEMS highlights,
 * notices first and never cut, then the newest; the highlights that do not fit
 * become lines of "also", which holds at most MAX_ALSO lines and counts the
 * rest.
 */
import type { ReleaseEntry, ReleaseItem } from './releases'

export const MAX_ITEMS = 5
export const MAX_ALSO = 8

export interface DigestItem extends ReleaseItem { version: string }
export interface DigestLine { text: string; version: string }

export interface Digest {
  items: DigestItem[]
  also: DigestLine[]
  /** Lines of "also" over MAX_ALSO, left to the full changelog. */
  moreCount: number
}

/**
 * Numeric X.Y.Z of a version, an optional leading v and a pre-release suffix
 * allowed; null otherwise. Build metadata (X.Y.Z+build, a test build made after
 * the release X.Y.Z) is allowed and, as SemVer says, does not count.
 */
export function parseVersion(version: string): { parts: [number, number, number]; pre: boolean } | null {
  const m = /^v?(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/.exec(version.trim())
  if (!m) return null
  return { parts: [Number(m[1]), Number(m[2]), Number(m[3])], pre: m[4] !== undefined }
}

/** Order of two versions (a pre-release before its release); NaN when either does not parse. */
export function compareVersions(a: string, b: string): number {
  const va = parseVersion(a)
  const vb = parseVersion(b)
  if (!va || !vb) return Number.NaN
  for (let i = 0; i < 3; i++) {
    if (va.parts[i] !== vb.parts[i]) return va.parts[i] - vb.parts[i]
  }
  return Number(vb.pre) - Number(va.pre)
}

/** The entries after `since` (exclusive) up to `now` (inclusive), newest first. */
export function releasesBetween(releases: readonly ReleaseEntry[], since: string, now: string): ReleaseEntry[] {
  return releases
    .filter(r => compareVersions(r.version, since) > 0 && compareVersions(r.version, now) <= 0)
    .sort((a, b) => compareVersions(b.version, a.version))
}

/** The entries up to `now` (a newer entry is not out yet), newest first. */
export function releasesUpTo(releases: readonly ReleaseEntry[], now: string): ReleaseEntry[] {
  return releases
    .filter(r => !parseVersion(now) || compareVersions(r.version, now) <= 0)
    .sort((a, b) => compareVersions(b.version, a.version))
}

/** Fold entries (newest first) into one digest under the limits. */
export function buildDigest(entries: readonly ReleaseEntry[]): Digest {
  const notices: DigestItem[] = []
  const highlights: DigestItem[] = []
  for (const entry of entries) {
    for (const item of entry.items) (item.notice ? notices : highlights).push({ ...item, version: entry.version })
  }
  const room = Math.max(0, MAX_ITEMS - notices.length)
  const shown = highlights.slice(0, room)
  const moved = new Set(highlights.slice(room))

  const lines: DigestLine[] = []
  for (const entry of entries) {
    for (const item of highlights) if (item.version === entry.version && moved.has(item)) lines.push({ text: item.title, version: entry.version })
    for (const text of entry.also) lines.push({ text, version: entry.version })
  }
  return {
    items: [...notices, ...shown],
    also: lines.slice(0, MAX_ALSO),
    moreCount: Math.max(0, lines.length - MAX_ALSO),
  }
}

export type Decision =
  /** since '' when the previous version is not known (an in-app update without a last version). */
  | { show: true; since: string; digest: Digest }
  | { show: false; remember: string | null }

/**
 * What to do at start: show the digest since `lastSeen`, or show nothing and
 * remember the running version (null: remember nothing). `updatedTo` is the
 * version an in-app update was installing (the former updater's mark): with
 * no last version known, an update to the running one still tells about it —
 * only its own release, the version it came from being unknown.
 */
export function decide(releases: readonly ReleaseEntry[], current: string, lastSeen: string | null, updatedTo: string | null = null): Decision {
  if (!parseVersion(current)) return { show: false, remember: null }
  if (!lastSeen || !parseVersion(lastSeen)) {
    const own = updatedTo !== null && compareVersions(updatedTo, current) === 0
      ? releases.filter(r => compareVersions(r.version, current) === 0)
      : []
    const digest = buildDigest(own)
    if (digest.items.length === 0 && digest.also.length === 0) return { show: false, remember: current }
    return { show: true, since: '', digest }
  }
  if (!(compareVersions(current, lastSeen) > 0)) return { show: false, remember: null }
  const digest = buildDigest(releasesBetween(releases, lastSeen, current))
  if (digest.items.length === 0 && digest.also.length === 0) return { show: false, remember: current }
  return { show: true, since: lastSeen, digest }
}
