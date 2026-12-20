/**
 * shellEnvMessage — what the Desktop's banner says about the read of the
 * user's login shell at start (Go's shellenv.go): why PATH lacks what the
 * shell's startup files add, and what to fix. null when there is nothing to
 * say: the interactive shell answered, or there is no login shell (Windows).
 */

/** The read's status, as GetShellEnvStatus gives it. */
export interface ShellEnvStatus {
  /** interactive | login | fallback (the known folders) | not-applicable */
  source: string
  /** timeout | no-answer | not-started; '' when the interactive shell answered */
  reason: string
  shell: string
  /** The startup file an interactive shell reads, as the user knows it (~/.zshrc). */
  file: string
  waitedSeconds: number
  /** The interactive shell timed out and may still answer. */
  waiting: boolean
}

const WAITING = ' VorPilot keeps waiting for a minute.'

export function shellEnvMessage(status: ShellEnvStatus): string | null {
  if (status.source === 'interactive' || status.source === 'not-applicable') return null
  const waiting = status.waiting ? WAITING : ''
  if (status.reason === 'not-started') {
    return `VorPilot could not start ${status.shell}, so it uses a fixed list of folders for PATH.`
  }
  if (status.source === 'fallback') {
    return `Your shell's startup files did not answer, so VorPilot uses a fixed list of folders for PATH.${waiting}`
  }
  const fix = ` Fix ${status.file}, then restart VorPilot.`
  if (status.reason === 'timeout') {
    return `${status.file} took longer than ${status.waitedSeconds} seconds, so VorPilot started without the tools it adds to PATH.${waiting}${fix}`
  }
  return `${status.file} ended without answering (exec, exit or a broken PATH), so VorPilot started without the tools it adds to PATH.${fix}`
}
