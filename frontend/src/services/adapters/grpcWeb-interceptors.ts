/**
 * grpcWeb-interceptors.ts — Connect-ES interceptors for GrpcWebAdapter.
 *
 * Interceptor chain (order matters):
 * 1. Auth failure interceptor — catches 401/Unauthenticated, triggers OIDC sign-out
 * 2. The installed extension's interceptors, if any (extensions/types.ts
 *    transportInterceptors — e.g. its guards and its routing)
 *
 * Design: factory pattern — each interceptor receives callbacks as closures,
 * atomic flags prevent cascade from concurrent RPCs. methodNameOf is shared
 * with an extension's interceptors.
 */

import { Code, ConnectError } from '@connectrpc/connect'
import type { Interceptor } from '@connectrpc/connect'
import { signOut } from '@/lib/signOut'

/**
 * Creates an interceptor that detects auth failures (HTTP 401 or gRPC
 * Unauthenticated) and triggers OIDC session recovery: disconnect adapter
 * state and redirect the browser to /oauth2/sign_out.
 *
 * @param disconnect - Callback to tear down adapter state (streams, clients).
 *                     Typically bound to GrpcWebAdapter.disconnect().
 */
export function createAuthFailureInterceptor(
  disconnect: () => void,
): Interceptor {
  let authFailed = false

  return (next) => async (req) => {
    // If already failed, skip — disconnect is in progress
    if (authFailed) throw new ConnectError('session expired', Code.Unauthenticated)

    try {
      return await next(req)
    } catch (err) {
      if (isAuthFailure(err) && !authFailed) {
        // OIDC session expired: disconnect + redirect
        authFailed = true
        disconnect()
        // Through lib/signOut: the extension's beforeSignOut runs here too.
        signOut('/oauth2/start')
      }
      throw err
    }
  }
}

/**
 * Detect auth failure: a ConnectError with Code.Unauthenticated. That also
 * covers a plain HTTP 401 from oauth2-proxy, which Connect-ES's gRPC-Web
 * response validation maps to Code.Unauthenticated. The message text is never
 * inspected: "401" also appears in ports (dial tcp …:4010), durations
 * (1.401s) and resource names, and matching it signed users out.
 */
function isAuthFailure(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.Unauthenticated
}

/**
 * Extract 'service/method' from Connect-ES request URL.
 * URL format: "https://host/scout.v1.ServiceName/MethodName"
 * Returns: "scout.v1.ServiceName/MethodName"
 */
export function methodNameOf(url: string): string {
  const parts = new URL(url, 'http://localhost').pathname.split('/')
  // Path: /scout.v1.ServiceName/MethodName
  if (parts.length >= 3) {
    return `${parts[parts.length - 2]}/${parts[parts.length - 1]}`
  }
  return ''
}
