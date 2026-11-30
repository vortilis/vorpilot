/**
 * kubeletAccess.ts — tells a refused GetNodeStats (the caller may not reach
 * kubelet: no nodes/proxy) from a failure worth retrying.
 * A viewer may list nodes without reaching kubelet; retrying the refusal every
 * cycle for every node would only produce refused requests and a "retrying"
 * indicator over empty gauges.
 *
 * Two shapes: gRPC-Web gives a ConnectError with a structured code; Wails
 * gives a plain Error whose message keeps Go's "code = PermissionDenied".
 */
import { Code, ConnectError } from '@connectrpc/connect'

const PERMISSION_DENIED_MSG_RX = /code\s*=\s*permission[_-]?denied/i

export function isPermissionDenied(err: unknown): boolean {
  if (err instanceof ConnectError) return err.code === Code.PermissionDenied
  const message = err instanceof Error ? err.message : typeof err === 'string' ? err : ''
  return PERMISSION_DENIED_MSG_RX.test(message)
}
