/**
 * execExitLine — the line ExecPanel writes into the terminal when the command
 * ends.
 *
 * The exit code is shown, with Scout's message only when it tells more than
 * the code: the command was killed, ran out of memory, or its pod is gone. A
 * plain exit (any code) has a message that only repeats the code. A session
 * Scout closed (idle, shutdown, cluster removed…) shows only why: its code is
 * the shell's answer to the close, not the command's.
 */
import type { ExitEvent } from '@/services/adapters/types-sessions'

export function execExitLine(event: Pick<ExitEvent, 'exitCode' | 'reason' | 'message'>): string {
  if (event.reason === 'SESSION_CLOSED') {
    return `\r\n[${event.message || 'Session closed'}]\r\n`
  }
  const detail = event.reason !== 'NORMAL' && event.message ? `: ${event.message}` : ''
  return `\r\n[Process exited with code ${event.exitCode}${detail}]\r\n`
}
