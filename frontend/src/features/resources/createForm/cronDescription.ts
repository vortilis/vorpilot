/**
 * cronDescription.ts — a CronJob schedule in words, under the schedule field.
 * It describes, never validates: the API server's parser decides what is
 * valid, and cronstrue accepts more than it does (seconds, Quartz's L W #).
 *
 * Only what Kubernetes takes is described: five fields, or one of the macros
 * (@daily…) from our own table — cronstrue does not read those. Anything else
 * (@every 5m, six fields) gets no description; the server says if it is wrong.
 * cronstrue is loaded on first use, English only, 24-hour times.
 */

/** The part of cronstrue used here. */
export interface CronDescriber {
  toString(expression: string, options: { use24HourTimeFormat: boolean; throwExceptionOnParseError: boolean }): string
}

const MACROS: Record<string, string> = {
  '@yearly': 'At 00:00 on January 1',
  '@annually': 'At 00:00 on January 1',
  '@monthly': 'At 00:00 on day 1 of the month',
  '@weekly': 'At 00:00 on Sunday',
  '@daily': 'At 00:00',
  '@midnight': 'At 00:00',
  '@hourly': 'At minute 0 of every hour',
}

/** The schedule in words, or null when there is nothing to say. */
export function describeSchedule(describer: CronDescriber, schedule: string): string | null {
  const text = schedule.trim()
  if (!text) return null
  if (text.startsWith('@')) return MACROS[text.toLowerCase()] ?? null
  if (text.split(/\s+/).length !== 5) return null
  try {
    return describer.toString(text, { use24HourTimeFormat: true, throwExceptionOnParseError: true })
  } catch {
    return null
  }
}

let loading: Promise<CronDescriber> | null = null

/** cronstrue, loaded once. */
export function loadDescriber(): Promise<CronDescriber> {
  loading ??= import('cronstrue').then(module => module.default as CronDescriber)
  return loading
}
