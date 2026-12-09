/**
 * useWhatsNew.ts — the Desktop's What's new dialog state, one per app:
 * checked once at start against the last version the user was told about
 * (localStorage); reopened with the same digest when the user comes back from
 * a screen one of its links opened. The notes of every release are in
 * Settings → About at any time (WhatsNewHistory).
 *
 * The running version is the frontend's own build stamp (VITE_APP_VERSION),
 * known at once — no wait for the backend, which made the former dialog miss
 * its turn. The key keeps the name the former dialog used, so a user who saw
 * it is not told again about the same release.
 */
import { readonly, ref, shallowRef } from 'vue'
import { RELEASES } from './releases'
import { decide, type Digest } from './whatsNew'

export const LAST_SEEN_KEY = 'vorp-update-last-seen-version'
/**
 * The former updater's mark: before an in-app install it saved the new
 * version's release text here. Read once, as the sign of an update for users
 * the former dialog never stored a last version for, then removed for good.
 */
export const FORMER_PENDING_KEY = 'vorp-update-pending-notes'

const open = ref(false)
/** The version the digest starts after ('' when not known, or before one was shown). */
const since = ref('')
/** The version the digest goes up to: the running one when it opened. */
const now = ref('')
const digest = shallowRef<Digest>({ items: [], also: [], moreCount: 0 })

function currentVersion(): string {
  return import.meta.env.VITE_APP_VERSION ?? 'dev'
}

function readLastSeen(): string | null {
  try {
    return localStorage.getItem(LAST_SEEN_KEY)
  } catch {
    return null
  }
}

/** The version the former updater was installing, removing its mark. */
function takeFormerUpdate(): string | null {
  try {
    const raw = localStorage.getItem(FORMER_PENDING_KEY)
    localStorage.removeItem(FORMER_PENDING_KEY)
    if (!raw) return null
    const version = (JSON.parse(raw) as { version?: unknown }).version
    return typeof version === 'string' ? version : null
  } catch {
    return null
  }
}

function remember(version: string): void {
  try {
    localStorage.setItem(LAST_SEEN_KEY, version)
  } catch {
    // Storage off: the digest shows again next start, nothing worse.
  }
}

/** At start: open the digest since the last version shown, or only remember this one. */
function checkAtStart(version = currentVersion()): void {
  const decision = decide(RELEASES, version, readLastSeen(), takeFormerUpdate())
  if (!decision.show) {
    if (decision.remember) remember(decision.remember)
    return
  }
  since.value = decision.since
  now.value = version
  digest.value = decision.digest
  open.value = true
}

/** Open again the digest shown this session (after a link took the user away). False when none was. */
function reopen(): boolean {
  if (!now.value) return false
  open.value = true
  return true
}

/** Close; its version counts as told. */
function dismiss(): void {
  open.value = false
  if (now.value) remember(now.value)
}

export function useWhatsNew() {
  return {
    open: readonly(open),
    since: readonly(since),
    now: readonly(now),
    digest: readonly(digest),
    checkAtStart,
    reopen,
    dismiss,
  }
}

/** Tests only: back to the state before any digest. */
export function __resetWhatsNewForTests(): void {
  open.value = false
  since.value = ''
  now.value = ''
  digest.value = { items: [], also: [], moreCount: 0 }
}
