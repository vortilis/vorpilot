/**
 * logsStreamButton — the logs panel's stream button for the stream's state:
 * Pause a live stream, Resume a paused one, Retry one that ended for good (a
 * rejected credential, a refused cluster). Resume and Retry are the same
 * resume(), named for what the user does.
 */
export interface LogsStreamButton {
  label: 'Pause' | 'Resume' | 'Retry'
  title: string
  /** resume() when true, stop() when false. */
  restart: boolean
}

export function logsStreamButton(paused: boolean, failed: boolean): LogsStreamButton {
  if (paused) return { label: 'Resume', title: 'Stream is paused — click to resume', restart: true }
  if (failed) return { label: 'Retry', title: 'The stream stopped — click to start it again', restart: true }
  return { label: 'Pause', title: 'Pause the stream', restart: false }
}
