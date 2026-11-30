/**
 * exec-input-rate.ts — Scout's stdin rate limit as the clients see it.
 *
 * Scout takes at most 100 stdin writes per second per exec session. A write
 * over it is ResourceExhausted and writes nothing, so the same input may go
 * again once the one-second window has passed. The web client gets a
 * ConnectError, Desktop a failed response whose error is the gRPC status text;
 * both carry Scout's message, which is what tells this refusal apart from
 * other ResourceExhausted answers (an extension's interceptor may refuse with one).
 */
import { Code, ConnectError } from '@connectrpc/connect'

/** Resends of one input refused for the rate. */
export const INPUT_RATE_LIMIT_RETRIES = 3
/** Pause before such a resend: Scout counts writes in one-second windows. */
export const INPUT_RATE_LIMIT_PAUSE_MS = 1_000

const RATE_LIMIT_MESSAGE = 'input rate limit exceeded'

/** Whether a refused input call is Scout's rate-limit refusal. */
export function isInputRateLimited(refusal: unknown): boolean {
  if (refusal instanceof ConnectError) {
    return refusal.code === Code.ResourceExhausted && refusal.rawMessage.startsWith(RATE_LIMIT_MESSAGE)
  }
  const text = refusal instanceof Error ? refusal.message : typeof refusal === 'string' ? refusal : ''
  return text.includes(`code = ResourceExhausted desc = ${RATE_LIMIT_MESSAGE}`)
}
