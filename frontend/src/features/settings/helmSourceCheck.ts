/**
 * helmSourceCheck.ts — the words of a chart source's check, shared by the
 * forms that add sources (Desktop's settings and an extension's own form):
 * what a passed check found, what a failed one says before "Save anyway", and
 * a guard that drops a check's answer once the form has changed under it.
 */

/** A check's answer: error is the short reason ("" when the source answered). */
export interface HelmSourceCheck {
  error: string
  /** Charts an HTTP repository's index lists; -1 for a registry. */
  charts: number
}

/**
 * What a passed check found, in one sentence. anonymous: the source goes
 * without credentials — a registry then shows only its public repositories,
 * and a chart in a private one is simply not found.
 */
export function checkPassedText(check: HelmSourceCheck, anonymous: boolean): string {
  if (check.charts >= 0) {
    return `The repository answered: its index lists ${check.charts} chart${check.charts === 1 ? '' : 's'}.`
  }
  return anonymous
    ? 'The registry answered. Without credentials, charts in its private repositories will not be found.'
    : 'The registry answered and let these credentials in.'
}

/** What a failed check says before "Save anyway". */
export function checkFailedText(check: HelmSourceCheck): string {
  return `The source could not be read: ${check.error}. Fix it, or save it anyway.`
}

/**
 * A counter of the form's versions: an answer to a Test or Save that began
 * before the latest edit is dropped (it speaks of a form that is gone, and
 * its "Save anyway" would save the edit unchecked).
 */
export function formGeneration() {
  let current = 0
  return {
    /** The form changed: older answers are stale. */
    bump: () => { current++ },
    /** Remember the form's version when a call starts; fresh() says whether it still holds. */
    start: () => {
      const at = current
      return () => at === current
    },
  }
}
