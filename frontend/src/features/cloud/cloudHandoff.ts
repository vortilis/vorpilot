/**
 * cloudHandoff.ts — what the wizard's result step passes over the restart
 * its write needs: the file and the contexts written. "Restart now" saves it
 * once (localStorage outlives the process; the route itself is restored by
 * reloadApp), and the result step takes it once after the restart and
 * removes it, so a later visit shows nothing stale. An old one (a restart
 * that came much later) is dropped unread.
 *
 * The edit's Undo lives in the process that made it: after the restart there
 * is none, and the result step says so.
 */

const HANDOFF_KEY = 'vorp:cloud-wizard-handoff'

/** A handoff older than this is ignored. */
export const HANDOFF_MAX_AGE_MS = 10 * 60 * 1000

export interface CloudHandoff {
  /** The kubeconfig file written. */
  file: string
  /** The contexts written, by their names. */
  contexts: string[]
  /** When it was saved (ms since the epoch). */
  at: number
}

export function saveHandoff(handoff: CloudHandoff): void {
  localStorage.setItem(HANDOFF_KEY, JSON.stringify(handoff))
}

/** The saved handoff, removed as it is read; null when none, unreadable or too old. */
export function takeHandoff(now = Date.now()): CloudHandoff | null {
  const saved = localStorage.getItem(HANDOFF_KEY)
  if (saved === null) return null
  localStorage.removeItem(HANDOFF_KEY)
  try {
    const handoff = JSON.parse(saved) as Partial<CloudHandoff>
    if (typeof handoff.file !== 'string' || !Array.isArray(handoff.contexts) || typeof handoff.at !== 'number') return null
    if (now - handoff.at > HANDOFF_MAX_AGE_MS || handoff.at > now) return null
    return { file: handoff.file, contexts: handoff.contexts.filter(c => typeof c === 'string'), at: handoff.at }
  } catch {
    return null
  }
}
